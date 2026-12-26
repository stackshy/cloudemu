package gcs

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// The three ACL surfaces GCS exposes. Bucket ACLs live at /b/{b}/acl, default
// object ACLs at /b/{b}/defaultObjectAcl and per-object ACLs at /b/{b}/o/{o}/acl.
const (
	aclScopeBucket        = "bucket"
	aclScopeDefaultObject = "defaultObject"
	aclScopeObject        = "object"

	aclModeInsert = "insert"
	aclModePatch  = "patch"

	roleOwner  = "OWNER"
	roleReader = "READER"
	roleWriter = "WRITER"

	predPrivate           = "private"
	predProjectPrivate    = "projectPrivate"
	predAuthenticatedRead = "authenticatedRead"
	predPublicRead        = "publicRead"

	entityAllUsers         = "allUsers"
	entityAllAuthenticated = "allAuthenticatedUsers"
	aclEtag                = "CAE="

	// aclProjectNumber matches the projectNumber every cloudemu bucket reports.
	aclProjectNumber = "123456789012"
	// aclOwnerEmail stands in for the uploading principal, whose identity the
	// emulator does not track.
	aclOwnerEmail = "cloudemu@cloudemu.iam.gserviceaccount.com"

	ublaDocsLink = "https://cloud.google.com/storage/docs/uniform-bucket-level-access"
)

// aclEntry is one access-control entry. It is both the stored form (persisted in
// snapshots) and the JSON exchanged with the wire handler, which stamps the
// kind/id/selfLink/bucket/object fields around it.
type aclEntry struct {
	Entity      string          `json:"entity"`
	Role        string          `json:"role"`
	Email       string          `json:"email,omitempty"`
	Domain      string          `json:"domain,omitempty"`
	ProjectTeam *aclProjectTeam `json:"projectTeam,omitempty"`
	Etag        string          `json:"etag,omitempty"`
}

type aclProjectTeam struct {
	ProjectNumber string `json:"projectNumber"`
	Team          string `json:"team"`
}

// Compile-checks the Mock keeps the exact signatures the GCS wire handler
// type-asserts for.
var _ interface {
	ListACLGCS(ctx context.Context, bucket, scope, object string) ([]byte, error)
	ListObjectACLGCS(ctx context.Context, bucket, object string, generation int64) ([]byte, error)
	GetACLGCS(ctx context.Context, bucket, scope, object, entity string) ([]byte, error)
	SetACLGCS(ctx context.Context, bucket, scope, object, mode string, entry []byte) ([]byte, error)
	ReplaceACLGCS(ctx context.Context, bucket, scope, object string, entries []byte) error
	DeleteACLGCS(ctx context.Context, bucket, scope, object, entity string) error
	ApplyPredefinedACLGCS(ctx context.Context, bucket, scope, object, predefined string) error
	ValidatePredefinedACLGCS(ctx context.Context, bucket, scope, predefined string) error
} = (*Mock)(nil)

func projectEntity(team string) string {
	return "project-" + team + "-" + aclProjectNumber
}

func newEntry(entity, role string) aclEntry {
	e := aclEntry{Entity: entity, Role: role, Etag: aclEtag}

	switch {
	case strings.HasPrefix(entity, "user-"), strings.HasPrefix(entity, "group-"):
		if rest := entity[strings.Index(entity, "-")+1:]; strings.Contains(rest, "@") {
			e.Email = rest
		}
	case strings.HasPrefix(entity, "domain-"):
		e.Domain = strings.TrimPrefix(entity, "domain-")
	case strings.HasPrefix(entity, "project-"):
		if team, ok := splitProjectEntity(entity); ok {
			e.ProjectTeam = &aclProjectTeam{ProjectNumber: aclProjectNumber, Team: team}
		}
	}

	return e
}

// splitProjectEntity parses project-{owners|editors|viewers}-{projectId}.
func splitProjectEntity(entity string) (team string, ok bool) {
	rest := strings.TrimPrefix(entity, "project-")
	team, project, found := strings.Cut(rest, "-")

	if !found || project == "" {
		return "", false
	}

	switch team {
	case "owners", "editors", "viewers":
		return team, true
	}

	return "", false
}

// validEntity reports whether entity is one of the documented ACL entity forms:
// user-, group-, domain-, project-{team}-{id}, allUsers, allAuthenticatedUsers.
func validEntity(entity string) bool {
	switch {
	case entity == entityAllUsers, entity == entityAllAuthenticated:
		return true
	case strings.HasPrefix(entity, "user-"):
		return len(entity) > len("user-")
	case strings.HasPrefix(entity, "group-"):
		return len(entity) > len("group-")
	case strings.HasPrefix(entity, "domain-"):
		return len(entity) > len("domain-")
	case strings.HasPrefix(entity, "project-"):
		_, ok := splitProjectEntity(entity)
		return ok
	}

	return false
}

func validRole(scope, role string) bool {
	if scope == aclScopeBucket {
		return role == roleOwner || role == roleReader || role == roleWriter
	}

	return role == roleOwner || role == roleReader
}

// projectPrivateACL is what a new bucket (and its default object ACL) starts
// with when no predefined ACL is requested.
func projectPrivateACL() []aclEntry {
	return []aclEntry{
		newEntry(projectEntity("owners"), roleOwner),
		newEntry(projectEntity("editors"), roleOwner),
		newEntry(projectEntity("viewers"), roleReader),
	}
}

// predefinedACL expands a predefinedAcl / predefinedDefaultObjectAcl value into
// its entries. The bucket and object tables differ: "private" grants the project
// owners on a bucket but the uploading principal on an object, and
// publicReadWrite / bucketOwner* each exist for only one of them.
func predefinedACL(scope, name string) ([]aclEntry, bool) {
	if scope == aclScopeBucket {
		return predefinedBucketACL(name)
	}

	owner := newEntry("user-"+aclOwnerEmail, roleOwner)

	switch name {
	case predPrivate:
		return []aclEntry{owner}, true
	case predProjectPrivate:
		return append([]aclEntry{owner}, projectPrivateACL()...), true
	case predAuthenticatedRead:
		return []aclEntry{owner, newEntry(entityAllAuthenticated, roleReader)}, true
	case predPublicRead:
		return []aclEntry{owner, newEntry(entityAllUsers, roleReader)}, true
	case "bucketOwnerRead":
		return []aclEntry{owner, newEntry(projectEntity("owners"), roleReader)}, true
	case "bucketOwnerFullControl":
		return []aclEntry{owner, newEntry(projectEntity("owners"), roleOwner)}, true
	}

	return nil, false
}

func predefinedBucketACL(name string) ([]aclEntry, bool) {
	owners := newEntry(projectEntity("owners"), roleOwner)

	switch name {
	case predPrivate:
		return []aclEntry{owners}, true
	case predProjectPrivate:
		return projectPrivateACL(), true
	case predAuthenticatedRead:
		return []aclEntry{owners, newEntry(entityAllAuthenticated, roleReader)}, true
	case predPublicRead:
		return []aclEntry{owners, newEntry(entityAllUsers, roleReader)}, true
	case "publicReadWrite":
		return []aclEntry{owners, newEntry(entityAllUsers, roleWriter)}, true
	}

	return nil, false
}

func cloneACL(in []aclEntry) []aclEntry {
	out := make([]aclEntry, len(in))
	copy(out, in)

	return out
}

// ublaACLError is the 400 real GCS answers any legacy ACL call with while
// uniform bucket-level access is enabled.
func ublaACLError(verb, scope string) error {
	noun := "a bucket"
	if scope == aclScopeObject {
		noun = "an object"
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Cannot %s legacy ACL for %s when uniform bucket-level access is enabled. Read more at %s", verb, noun, ublaDocsLink)
}

// aclView returns the effective ACL for a scope; the caller holds bkt.mu. A
// bucket restored from a snapshot that predates ACL storage reads back the
// projectPrivate default instead of an empty list.
func aclView(bkt *bucketMeta, scope string, obj *gcsObject) []aclEntry {
	switch scope {
	case aclScopeBucket:
		if bkt.acl == nil {
			return projectPrivateACL()
		}

		return bkt.acl
	case aclScopeDefaultObject:
		if bkt.defaultObjectACL == nil {
			return projectPrivateACL()
		}

		return bkt.defaultObjectACL
	}

	return obj.ACL
}

// aclTarget resolves the bucket (and object for the object scope) an ACL call
// addresses and rejects it with 400 when UBLA is on. On success it returns with
// bkt.mu held; the caller unlocks it.
func (m *Mock) aclTarget(bucket, scope, object, verb string) (*bucketMeta, *gcsObject, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	var obj *gcsObject

	if scope == aclScopeObject {
		if obj, ok = bkt.objects.Get(object); !ok {
			return nil, nil, cerrors.Newf(cerrors.NotFound, "No such object: %s/%s", bucket, object)
		}
	}

	bkt.mu.Lock()

	if bkt.ublaEnabled {
		bkt.mu.Unlock()
		return nil, nil, ublaACLError(verb, scope)
	}

	return bkt, obj, nil
}

// putACL stores entries for the scope; the caller holds bkt.mu. Object ACLs are
// copy-on-write so a concurrent reader never sees a half-updated object.
func putACL(bkt *bucketMeta, scope string, obj *gcsObject, entries []aclEntry) {
	if entries == nil {
		entries = []aclEntry{}
	}

	switch scope {
	case aclScopeBucket:
		bkt.acl = entries
	case aclScopeDefaultObject:
		bkt.defaultObjectACL = entries
	default:
		next := *obj
		next.ACL = entries
		bkt.objects.Set(obj.Key, &next)
	}
}

// ListACLGCS returns the scope's ACL entries as a JSON array.
func (m *Mock) ListACLGCS(_ context.Context, bucket, scope, object string) ([]byte, error) {
	bkt, obj, err := m.aclTarget(bucket, scope, object, "list")
	if err != nil {
		return nil, err
	}

	defer bkt.mu.Unlock()

	return json.Marshal(cloneACL(aclView(bkt, scope, obj)))
}

// ListObjectACLGCS returns the ACL entries of one generation of an object (live,
// noncurrent or soft-deleted) as a JSON array.
func (m *Mock) ListObjectACLGCS(_ context.Context, bucket, object string, generation int64) ([]byte, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	obj, ok := findGeneration(bkt, object, &generation)
	if !ok {
		obj, ok = m.findSoftDeleted(bkt, object, generation)
	}

	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "No such object: %s/%s", bucket, object)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	if bkt.ublaEnabled {
		return nil, ublaACLError("list", aclScopeObject)
	}

	return json.Marshal(cloneACL(obj.ACL))
}

// GetACLGCS returns one entry by entity, or NotFound.
func (m *Mock) GetACLGCS(_ context.Context, bucket, scope, object, entity string) ([]byte, error) {
	bkt, obj, err := m.aclTarget(bucket, scope, object, "get")
	if err != nil {
		return nil, err
	}

	defer bkt.mu.Unlock()

	for _, e := range aclView(bkt, scope, obj) {
		if e.Entity == entity {
			return json.Marshal(e)
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "No such entity: %s", entity)
}

func checkEntry(scope string, e *aclEntry, requireRole bool) error {
	if e.Entity == "" {
		return cerrors.New(cerrors.InvalidArgument, "Required: entity")
	}

	if !validEntity(e.Entity) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid entity: %s", e.Entity)
	}

	if e.Role == "" && requireRole {
		return cerrors.New(cerrors.InvalidArgument, "Required: role")
	}

	if e.Role != "" && !validRole(scope, e.Role) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid role: %s", e.Role)
	}

	return nil
}

// SetACLGCS inserts, updates or patches one entry, creating it when absent;
// patch keeps the current role when none is sent.
func (m *Mock) SetACLGCS(_ context.Context, bucket, scope, object, mode string, entry []byte) ([]byte, error) {
	var in aclEntry
	if err := json.Unmarshal(entry, &in); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	if err := checkEntry(scope, &in, mode != aclModePatch); err != nil {
		return nil, err
	}

	bkt, obj, err := m.aclTarget(bucket, scope, object, mode)
	if err != nil {
		return nil, err
	}

	defer bkt.mu.Unlock()

	cur := cloneACL(aclView(bkt, scope, obj))
	idx := slices.IndexFunc(cur, func(e aclEntry) bool { return e.Entity == in.Entity })

	// Insert, update and patch all upsert, as real GCS does: the Go client's
	// ACLHandle.Set is an update on an entity that does not exist yet.
	if idx >= 0 && in.Role == "" {
		in.Role = cur[idx].Role
	}

	if in.Role == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Required: role")
	}

	out := newEntry(in.Entity, in.Role)

	if err := publicACLBlocked(bkt, []aclEntry{out}); err != nil {
		return nil, err
	}

	if idx >= 0 {
		cur[idx] = out
	} else {
		cur = append(cur, out)
	}

	putACL(bkt, scope, obj, cur)

	return json.Marshal(out)
}

// ReplaceACLGCS overwrites the scope's whole ACL, as a buckets.insert or
// objects.insert body carrying `acl` / `defaultObjectAcl` does.
func (m *Mock) ReplaceACLGCS(_ context.Context, bucket, scope, object string, entries []byte) error {
	var in []aclEntry
	if err := json.Unmarshal(entries, &in); err != nil {
		return cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	out, err := buildACL(scope, in)
	if err != nil {
		return err
	}

	bkt, obj, err := m.aclTarget(bucket, scope, object, "insert")
	if err != nil {
		return err
	}

	defer bkt.mu.Unlock()

	if err := publicACLBlocked(bkt, out); err != nil {
		return err
	}

	putACL(bkt, scope, obj, out)

	return nil
}

// buildACL validates and normalizes a caller-supplied entry list, the last
// entry winning when an entity repeats.
func buildACL(scope string, in []aclEntry) ([]aclEntry, error) {
	out := make([]aclEntry, 0, len(in))
	pos := map[string]int{}

	for _, e := range in {
		if err := checkEntry(scope, &e, true); err != nil {
			return nil, err
		}

		ne := newEntry(e.Entity, e.Role)

		if i, dup := pos[e.Entity]; dup {
			out[i] = ne
			continue
		}

		pos[e.Entity] = len(out)
		out = append(out, ne)
	}

	return out, nil
}

// DeleteACLGCS removes one entry, or NotFound when the entity has no entry.
func (m *Mock) DeleteACLGCS(_ context.Context, bucket, scope, object, entity string) error {
	bkt, obj, err := m.aclTarget(bucket, scope, object, "delete")
	if err != nil {
		return err
	}

	defer bkt.mu.Unlock()

	cur := aclView(bkt, scope, obj)
	out := make([]aclEntry, 0, len(cur))

	for _, e := range cur {
		if e.Entity != entity {
			out = append(out, e)
		}
	}

	if len(out) == len(cur) {
		return cerrors.Newf(cerrors.NotFound, "No such entity: %s", entity)
	}

	putACL(bkt, scope, obj, out)

	return nil
}

// ValidatePredefinedACLGCS checks, without writing anything, that predefined is a
// known value for the scope and that the bucket exists and accepts legacy ACLs.
func (m *Mock) ValidatePredefinedACLGCS(_ context.Context, bucket, scope, predefined string) error {
	if _, ok := predefinedACL(scope, predefined); !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid Value: %s", predefined)
	}

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	if bkt.ublaEnabled {
		return ublaACLError("insert", scope)
	}

	return nil
}

// ApplyPredefinedACLGCS replaces the scope's ACL with a predefined set.
func (m *Mock) ApplyPredefinedACLGCS(_ context.Context, bucket, scope, object, predefined string) error {
	entries, ok := predefinedACL(scope, predefined)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid Value: %s", predefined)
	}

	bkt, obj, err := m.aclTarget(bucket, scope, object, "insert")
	if err != nil {
		return err
	}

	defer bkt.mu.Unlock()

	if err := publicACLBlocked(bkt, entries); err != nil {
		return err
	}

	putACL(bkt, scope, obj, entries)

	return nil
}

// newObjectACL computes the ACL a freshly written object starts with: the
// caller's predefinedAcl or explicit acl when given, else a snapshot of the
// bucket's default object ACL taken now. A bucket with UBLA enabled has no
// legacy ACLs, so an explicit ACL request is rejected and nothing is stored.
func newObjectACL(bkt *bucketMeta, attrs *driver.GCSObjectAttrs) ([]aclEntry, error) {
	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	requested := attrs != nil && (attrs.PredefinedACL != "" || len(attrs.ACLJSON) > 0)

	if bkt.ublaEnabled {
		if requested {
			return nil, ublaACLError("insert", aclScopeObject)
		}

		return nil, nil
	}

	if !requested {
		return cloneACL(aclView(bkt, aclScopeDefaultObject, nil)), nil
	}

	entries, err := requestedObjectACL(attrs)
	if err != nil {
		return nil, err
	}

	if err := publicACLBlocked(bkt, entries); err != nil {
		return nil, err
	}

	return entries, nil
}

func requestedObjectACL(attrs *driver.GCSObjectAttrs) ([]aclEntry, error) {
	if attrs.PredefinedACL != "" {
		entries, ok := predefinedACL(aclScopeObject, attrs.PredefinedACL)
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid Value: %s", attrs.PredefinedACL)
		}

		return entries, nil
	}

	var in []aclEntry
	if err := json.Unmarshal(attrs.ACLJSON, &in); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	return buildACL(aclScopeObject, in)
}
