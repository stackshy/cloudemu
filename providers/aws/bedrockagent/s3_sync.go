package bedrockagent

import (
	"context"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/objstore"
	"github.com/stackshy/cloudemu/v2/services/bedrockagent/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// S3 data-source sync constants.
const (
	s3ARNPrefix      = "arn:aws:s3:::"
	roleARNMarker    = ":role/"
	metadataSuffix   = ".metadata.json"
	bucketARNMarker  = ":::"
	maxSyncListPages = 1000
)

// textExtensions are the S3 object types the sync indexes as text. Other
// supported types (PDF, Word, Excel) need a document parser the emulator does
// not have; the sync counts them as failed.
//
//nolint:gochecknoglobals // fixed lookup table.
var textExtensions = map[string]bool{".txt": true, ".md": true, ".html": true, ".htm": true, ".csv": true, ".json": true}

// ObjectReader is the part of S3 a knowledge-base sync reads.
type ObjectReader = objstore.ReadLister

// SetObjectStore links the mock to S3, so ingestion jobs over S3 data sources
// index the bucket's objects and S3 documents ingested directly are read.
func (m *Mock) SetObjectStore(r ObjectReader) { m.objects = r }

// RoleAuthorizer is the part of IAM an ingestion job uses to read S3 as the
// knowledge base's service role.
type RoleAuthorizer interface {
	GetRole(ctx context.Context, name string) (*iamdriver.RoleInfo, error)
	EvaluatePermission(ctx context.Context, req iamdriver.EvalRequest) iamdriver.Decision
}

// SetRoleAuthorizer links the mock to IAM. Under --enforce-auth an ingestion
// job then reads the bucket as the knowledge base's role, as Bedrock does: a
// role that does not exist or can't list the bucket fails the job, and objects
// it can't read count as failed documents.
func (m *Mock) SetRoleAuthorizer(a RoleAuthorizer) { m.roles = a }

// s3SourceConfig is the S3 part of a data source configuration.
type s3SourceConfig struct {
	Type            string `json:"type"`
	S3Configuration *struct {
		BucketArn         string   `json:"bucketArn"`
		InclusionPrefixes []string `json:"inclusionPrefixes"`
	} `json:"s3Configuration"`
}

// s3Object is one object a sync found, with its sidecar metadata file.
type s3Object struct {
	key, etag, contentType string
	metadataKey            string
}

// s3Source is the bucket an ingestion job reads, and the role it reads it as.
type s3Source struct {
	bucket   string
	prefixes []string
	roleARN  string
}

// s3SourceOf returns the bucket ds reads, or nil when it is not an S3 source
// the emulator can read. Callers hold mu.
func (m *Mock) s3SourceOf(ds *driver.DataSource) *s3Source {
	var cfg s3SourceConfig
	if m.objects == nil || json.Unmarshal(ds.DataSourceConfiguration, &cfg) != nil ||
		cfg.Type != driver.DocumentSourceS3 || cfg.S3Configuration == nil {
		return nil
	}

	src := &s3Source{prefixes: cfg.S3Configuration.InclusionPrefixes}
	_, src.bucket, _ = strings.Cut(cfg.S3Configuration.BucketArn, bucketARNMarker)

	if kb, ok := m.knowledge.Get(ds.KnowledgeBaseID); ok {
		src.roleARN = kb.RoleArn
	}

	return src
}

// s3Listing is what a job read from its bucket.
type s3Listing struct {
	bucket   string
	sidecars int
	objects  []s3Content
}

// s3Content is one document of the bucket: its text and sidecar attributes.
// denied is an object the role may not read, unread one that is no text the
// emulator indexes; both count as failed documents.
type s3Content struct {
	s3Object
	denied, unread bool
	text           string
	metadata       json.RawMessage
}

// readS3Source reads the documents of src. A bucket that can't be listed fails
// the job and leaves the index as it was. S3 and IAM are other services, so
// callers hold no lock.
func (m *Mock) readS3Source(ctx context.Context, src *s3Source) (*s3Listing, error) {
	access, err := m.roleAccess(ctx, src.roleARN)
	if err != nil {
		return nil, err
	}

	if !access.allows(ctx, "s3:ListBucket", s3ARNPrefix+src.bucket) {
		return nil, errors.Newf(errors.PermissionDenied,
			"%s is not authorized to perform: s3:ListBucket on resource: %s%s", access.roleARN, s3ARNPrefix, src.bucket)
	}

	all, err := m.listObjects(ctx, src.bucket, src.prefixes)
	if err != nil {
		return nil, err
	}

	objects, sidecars := splitSidecars(all)
	out := &s3Listing{bucket: src.bucket, sidecars: sidecars}

	for _, o := range objects {
		c := s3Content{s3Object: o, denied: !access.allows(ctx, "s3:GetObject", s3ARNPrefix+src.bucket+"/"+o.key)}

		if !c.denied {
			text, ok := m.readText(ctx, src.bucket, o.key, o.contentType)
			c.text, c.unread = text, !ok
		}

		if !c.denied && !c.unread {
			c.metadata = m.readSidecar(ctx, src.bucket, o.metadataKey)
		}

		out.objects = append(out.objects, c)
	}

	return out, nil
}

// indexListing makes the data source's documents match what the job read: it
// indexes new and changed text objects (with their <key>.metadata.json
// attributes) and removes documents whose object is gone. Callers hold mu.
func (m *Mock) indexListing(kbID, dsID string, found *s3Listing) driver.IngestionJobStatistics {
	stats := driver.IngestionJobStatistics{
		NumberOfDocumentsScanned:         int64(len(found.objects)),
		NumberOfMetadataDocumentsScanned: int64(found.sidecars),
	}
	seen := map[string]bool{}

	for i := range found.objects {
		seen[m.indexObject(kbID, dsID, found.bucket, &found.objects[i], &stats)] = true
	}

	stats.NumberOfDocumentsDeleted = m.pruneSynced(kbID, dsID, seen)

	return stats
}

// indexObject indexes one S3 object into the data source when it is new or
// changed, counts the outcome in stats and returns the document's key.
func (m *Mock) indexObject(kbID, dsID, bucket string, o *s3Content, stats *driver.IngestionJobStatistics) string {
	id := driver.DocumentIdentifier{DataSourceType: driver.DocumentSourceS3, S3URI: s3URIPrefix + bucket + "/" + o.key}
	key := documentKey(kbID, dsID, id)

	if o.denied || o.unread {
		stats.NumberOfDocumentsFailed++

		return key
	}

	prev, existed := m.documents.Get(key)

	switch {
	case !existed:
		stats.NumberOfNewDocumentsIndexed++
	case prev.ETag != o.etag:
		stats.NumberOfModifiedDocumentsIndexed++
	case string(prev.Metadata) != string(o.metadata):
		stats.NumberOfMetadataDocumentsModified++
	default:
		return key
	}

	m.documents.Set(key, &storedDocument{
		Detail: driver.DocumentDetail{KnowledgeBaseID: kbID, DataSourceID: dsID, Identifier: id,
			Status: driver.DocumentIndexed, UpdatedAt: m.now()},
		Metadata: o.metadata, Text: o.text, ETag: o.etag, Synced: true,
	})

	return key
}

// pruneSynced removes the data source's synced documents whose object is gone
// and returns how many it removed.
func (m *Mock) pruneSynced(kbID, dsID string, seen map[string]bool) int64 {
	var deleted int64

	for key, d := range m.documents.All() {
		if d.Synced && strings.HasPrefix(key, versionKey(kbID, dsID)+"/") && !seen[key] {
			m.documents.Delete(key)

			deleted++
		}
	}

	return deleted
}

// roleAccess is how an ingestion job may read S3: as the knowledge base's
// role under --enforce-auth, without checks otherwise.
type roleAccess struct {
	roles    RoleAuthorizer
	roleName string
	roleARN  string
}

// roleAccess resolves the knowledge base's service role when access is
// enforced; a role that does not exist fails the job.
func (m *Mock) roleAccess(ctx context.Context, roleARN string) (roleAccess, error) {
	if m.roles == nil || !m.opts.EnforceAuth {
		return roleAccess{}, nil
	}

	name := roleARN
	if _, rest, found := strings.Cut(roleARN, roleARNMarker); found {
		name = path.Base(rest)
	}

	if _, err := m.roles.GetRole(ctx, name); err != nil {
		return roleAccess{}, errors.Newf(errors.PermissionDenied,
			"The knowledge base's service role %s can't be assumed: %s", roleARN, errors.Message(err))
	}

	return roleAccess{roles: m.roles, roleName: name, roleARN: roleARN}, nil
}

// allows reports whether the role may perform action on resource; with no
// role (access not enforced) everything is allowed.
func (a roleAccess) allows(ctx context.Context, action, resource string) bool {
	if a.roles == nil {
		return true
	}

	return a.roles.EvaluatePermission(ctx, iamdriver.EvalRequest{
		Principal: a.roleName, Action: action, Resource: resource, ResourceKnown: true,
	}) == iamdriver.DecisionAllowed
}

// listObjects lists the bucket's objects under the inclusion prefixes (all of
// it when there are none), by key.
func (m *Mock) listObjects(ctx context.Context, bucket string, prefixes []string) (map[string]storagedriver.ObjectInfo, error) {
	if len(prefixes) == 0 {
		prefixes = []string{""}
	}

	all := map[string]storagedriver.ObjectInfo{}

	for _, prefix := range prefixes {
		token := ""

		for range maxSyncListPages {
			res, err := m.objects.ListObjects(ctx, bucket, storagedriver.ListOptions{Prefix: prefix, PageToken: token})
			if err != nil {
				return nil, errors.Newf(errors.FailedPrecondition, "The data source's S3 bucket %s can't be listed: %s",
					bucket, errors.Message(err))
			}

			for i := range res.Objects {
				all[res.Objects[i].Key] = res.Objects[i]
			}

			if token = res.NextPageToken; token == "" {
				break
			}
		}
	}

	return all, nil
}

// splitSidecars separates documents from <key>.metadata.json files, pairing
// each document with its sidecar, sorted by key.
func splitSidecars(all map[string]storagedriver.ObjectInfo) (objects []s3Object, sidecars int) {
	for _, key := range slices.Sorted(maps.Keys(all)) {
		switch {
		case strings.HasSuffix(key, metadataSuffix):
			sidecars++
		case strings.HasSuffix(key, "/"):
		default:
			o := s3Object{key: key, etag: all[key].ETag, contentType: all[key].ContentType}
			if _, ok := all[key+metadataSuffix]; ok {
				o.metadataKey = key + metadataSuffix
			}

			objects = append(objects, o)
		}
	}

	return objects, sidecars
}

// readText returns an object's text when it is a text type the sync indexes.
func (m *Mock) readText(ctx context.Context, bucket, key, contentType string) (string, bool) {
	if !textExtensions[strings.ToLower(path.Ext(key))] && !strings.HasPrefix(contentType, "text/") {
		return "", false
	}

	obj, err := m.objects.GetObject(ctx, bucket, key)
	if err != nil || !utf8.Valid(obj.Data) {
		return "", false
	}

	return string(obj.Data), true
}

// readSidecar converts a <key>.metadata.json file ({"metadataAttributes":
// {name: value}}, each value plain JSON or a typed {"value": {...}}) into the
// IN_LINE_ATTRIBUTE document metadata IngestKnowledgeBaseDocuments takes.
func (m *Mock) readSidecar(ctx context.Context, bucket, key string) json.RawMessage {
	if key == "" {
		return nil
	}

	obj, err := m.objects.GetObject(ctx, bucket, key)
	if err != nil {
		return nil
	}

	var file struct {
		MetadataAttributes map[string]json.RawMessage `json:"metadataAttributes"`
	}

	if json.Unmarshal(obj.Data, &file) != nil || len(file.MetadataAttributes) == 0 {
		return nil
	}

	attrs := make([]inlineAttribute, 0, len(file.MetadataAttributes))

	for _, name := range slices.Sorted(maps.Keys(file.MetadataAttributes)) {
		if v, ok := sidecarValue(file.MetadataAttributes[name]); ok {
			attrs = append(attrs, inlineAttribute{Key: name, Value: v})
		}
	}

	out, err := json.Marshal(documentMetadata{Type: metadataInline, InlineAttributes: attrs})
	if err != nil {
		return nil
	}

	return out
}

// sidecarValue reads one sidecar attribute: a typed {"value": {...}} or a
// plain string, number, boolean or list of strings.
func sidecarValue(raw json.RawMessage) (attributeValue, bool) {
	var typed struct {
		Value *attributeValue `json:"value"`
	}

	if json.Unmarshal(raw, &typed) == nil && typed.Value != nil && typed.Value.Type != "" {
		return *typed.Value, true
	}

	var plain any
	if json.Unmarshal(raw, &plain) != nil {
		return attributeValue{}, false
	}

	return plainAttribute(plain)
}

// plainAttribute types a plain JSON sidecar value.
func plainAttribute(plain any) (attributeValue, bool) {
	switch v := plain.(type) {
	case string:
		return attributeValue{Type: attrString, StringValue: &v}, true
	case float64:
		return attributeValue{Type: attrNumber, NumberValue: &v}, true
	case bool:
		return attributeValue{Type: attrBoolean, BooleanValue: &v}, true
	case []any:
		list := make([]string, 0, len(v))

		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return attributeValue{}, false
			}

			list = append(list, s)
		}

		return attributeValue{Type: attrStringList, StringListValue: list}, true
	default:
		return attributeValue{}, false
	}
}
