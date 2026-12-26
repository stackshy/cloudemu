package pubsub

import (
	"context"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/internal/pubsubschema"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Resource fields the update rules name.
const (
	fieldName              = "name"
	fieldTopic             = "topic"
	fieldLabels            = "labels"
	fieldExpireTime        = "expireTime"
	fieldState             = "state"
	fieldTags              = "tags"
	fieldMessageTransforms = "messageTransforms"
	fieldMessageRetention  = "messageRetentionDuration"
)

// ParseUpdateMask splits a comma-separated field mask. The paths are returned
// in lowerCamelCase, whichever spelling the client used. An empty mask, or a
// path that is not a field of the resource, is refused.
func (*Mock) ParseUpdateMask(resource, mask string) ([]string, error) {
	parts := strings.Split(mask, ",")
	out := make([]string, 0, len(parts))

	for _, raw := range parts {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}

		path := pubsubschema.CamelCase(raw)
		if field, _, _ := strings.Cut(path, "."); !slices.Contains(resourceFields(resource), field) {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"Invalid update_mask provided in the Update%sRequest: '%s' is not a known %s field.",
				resource, raw, resource)
		}

		out = append(out, path)
	}

	if len(out) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "updateMask must be specified and non-empty")
	}

	return out, nil
}

// resourceFields returns the fields of a Pub/Sub resource, modeled here or not.
func resourceFields(resource string) []string {
	switch resource {
	case "Topic":
		return []string{
			fieldName, fieldLabels, fieldMessageRetention, "schemaSettings", "kmsKeyName", "messageStoragePolicy",
			fieldState, fieldTags, fieldMessageTransforms, "satisfiesPzs", "ingestionDataSourceSettings",
		}
	case "Subscription":
		return []string{
			fieldName, fieldTopic, "filter", "enableMessageOrdering", "detached", fieldState, fieldTags,
			fieldMessageTransforms, "topicMessageRetentionDuration", "analyticsHubSubscriptionInfo",
			"ackDeadlineSeconds", "retryPolicy", "deadLetterPolicy", "pushConfig", "bigqueryConfig",
			"cloudStorageConfig", "bigtableConfig", fieldLabels, fieldMessageRetention, "expirationPolicy",
			"retainAckedMessages", "enableExactlyOnceDelivery",
		}
	case "Snapshot":
		return []string{fieldName, fieldTopic, fieldLabels, fieldExpireTime}
	}

	return nil
}

// CheckSchemaSettings refuses topic settings that name an unknown encoding,
// schema or revision, or an empty revision range.
func (m *Mock) CheckSchemaSettings(ctx context.Context, s driver.GCPSchemaSettings) error {
	if !validEncoding(s.Encoding) {
		return cerrors.New(cerrors.InvalidArgument, "schemaSettings.encoding must be JSON or BINARY")
	}

	rec, ok := m.schemas.Get(m.nativeRefKey(ctx, s.Schema))
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "Schema not found: %s", s.Schema)
	}

	first, last, ok := rec.seqRange(&s)
	if !ok || rec.isDeleted(s.FirstRevisionID) || rec.isDeleted(s.LastRevisionID) {
		return cerrors.Newf(cerrors.NotFound, "Schema revision not found for %s", s.Schema)
	}

	if first > last {
		return cerrors.New(cerrors.InvalidArgument, "schemaSettings.firstRevisionId must not be newer than lastRevisionId")
	}

	return nil
}

// TopicSchemas returns the remaining revisions in the range a topic allows.
func (m *Mock) TopicSchemas(ctx context.Context, s driver.GCPSchemaSettings) ([]driver.GCPSchema, error) {
	if s.Schema == driver.GCPDeletedSchema {
		return nil, cerrors.New(cerrors.FailedPrecondition, "the topic's schema has been deleted")
	}

	rec, ok := m.schemas.Get(m.nativeRefKey(ctx, s.Schema))
	if !ok {
		return nil, nil
	}

	revs := rec.revisionsIn(&s)
	if len(revs) == 0 {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"every revision of %s in the topic's schema revision range has been deleted", s.Schema)
	}

	return revs, nil
}

// CheckTopicMessages refuses messages that conform to none of the Avro
// revisions. Protocol buffer schemas are not checked.
func (*Mock) CheckTopicMessages(s driver.GCPSchemaSettings, revisions []driver.GCPSchema, messages [][]byte) error {
	accepted := acceptedRevisions(revisions)
	if len(accepted) == 0 {
		return nil
	}

	for _, data := range messages {
		if !conforms(accepted, data, s.Encoding == encodingBinary) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Request contains an invalid argument: the message does not conform to the schema %s", s.Schema)
		}
	}

	return nil
}

// seqRange returns the sequence numbers of the topic's first and last allowed
// revisions, with ok false when a named revision never existed. A deleted
// revision keeps its place in the history, so a range that names it starts at
// the next revision or ends at the previous one.
func (r *schemaRecord) seqRange(s *driver.GCPSchemaSettings) (first, last int, ok bool) {
	first, last = 0, r.Counter
	foundFirst, foundLast := true, true

	if s.FirstRevisionID != "" {
		first, foundFirst = r.seqOf(s.FirstRevisionID)
	}

	if s.LastRevisionID != "" {
		last, foundLast = r.seqOf(s.LastRevisionID)
	}

	return first, last, foundFirst && foundLast
}

// seqOf returns the sequence number of a current or deleted revision.
func (r *schemaRecord) seqOf(id string) (seq int, ok bool) {
	if idx := r.revision(id); idx >= 0 {
		return r.Revisions[idx].Seq, true
	}

	seq, ok = r.Deleted[id]

	return seq, ok
}

func (r *schemaRecord) isDeleted(id string) bool {
	_, ok := r.Deleted[id]

	return ok
}

// revisionsIn returns the remaining revisions in the topic's allowed range.
func (r *schemaRecord) revisionsIn(s *driver.GCPSchemaSettings) []driver.GCPSchema {
	first, last, ok := r.seqRange(s)
	if !ok {
		return nil
	}

	var out []driver.GCPSchema

	for i := range r.Revisions {
		if seq := r.Revisions[i].Seq; seq >= first && seq <= last {
			out = append(out, *r.view(&r.Revisions[i]))
		}
	}

	return out
}

// acceptedRevisions parses the Avro revisions.
func acceptedRevisions(revs []driver.GCPSchema) []*pubsubschema.Avro {
	var out []*pubsubschema.Avro

	for i := range revs {
		if !strings.EqualFold(revs[i].Type, schemaTypeAvro) {
			continue
		}

		if t, err := pubsubschema.ParseAvro(revs[i].Definition); err == nil {
			out = append(out, t)
		}
	}

	return out
}

func conforms(accepted []*pubsubschema.Avro, data []byte, binaryEncoded bool) bool {
	for _, t := range accepted {
		if t.Matches(data, binaryEncoded) {
			return true
		}
	}

	return false
}

// nativeNow is the time stamped on schemas and snapshots.
func (m *Mock) nativeNow() time.Time { return m.opts.Clock.Now().UTC() }

func (m *Mock) nativeProject(ctx context.Context) string {
	return projectctx.ProjectOr(ctx, m.opts.ProjectID)
}

// nativeKey is the store key of a schema or snapshot in the project of ctx.
func (m *Mock) nativeKey(ctx context.Context, name string) string {
	return projectctx.Key(m.nativeProject(ctx), name)
}

// nativeRefProject is the project a reference names, or else the one of ctx.
func (m *Mock) nativeRefProject(ctx context.Context, ref string) string {
	if p := projectctx.FromPath(ref); p != "" {
		return p
	}

	return m.nativeProject(ctx)
}

// nativeRefKey is the store key of a reference: a full resource name resolves
// in its own project, a short one in the project of ctx.
func (m *Mock) nativeRefKey(ctx context.Context, ref string) string {
	return projectctx.Key(m.nativeRefProject(ctx, ref), shortName(ref))
}

// shortName returns the trailing segment of a resource path.
func shortName(full string) string { return full[strings.LastIndex(full, "/")+1:] }
