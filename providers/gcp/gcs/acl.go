package gcs

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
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

var _ driver.GCSACLs = (*Mock)(nil)

func projectEntity(team, number string) string {
	return "project-" + team + "-" + number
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
			e.ProjectTeam = &aclProjectTeam{ProjectNumber: entityNumber(entity), Team: team}
		}
	}

	return e
}

// entityNumber is the project number a project entity names. One written with a
// project ID gets the fallback until numberEntities looks the project up.
func entityNumber(entity string) string {
	project := entityProject(entity)
	if _, err := strconv.ParseUint(project, 10, 64); err != nil {
		return fallbackProjectNumber
	}

	return project
}

// entityProject is the ID or number in project-{team}-{project}.
func entityProject(entity string) string {
	_, project, _ := strings.Cut(strings.TrimPrefix(entity, "project-"), "-")

	return project
}

// numberEntities gives the entries that name a project by its ID that
// project's number.
func (m *Mock) numberEntities(entries []aclEntry) {
	for i := range entries {
		if entries[i].ProjectTeam == nil {
			continue
		}

		project := entityProject(entries[i].Entity)
		if _, err := strconv.ParseUint(project, 10, 64); err != nil {
			entries[i].ProjectTeam = &aclProjectTeam{ProjectNumber: m.projectNumber(project), Team: entries[i].ProjectTeam.Team}
		}
	}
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
func projectPrivateACL(number string) []aclEntry {
	return []aclEntry{
		newEntry(projectEntity("owners", number), roleOwner),
		newEntry(projectEntity("editors", number), roleOwner),
		newEntry(projectEntity("viewers", number), roleReader),
	}
}

// predefinedACL expands a predefinedAcl / predefinedDefaultObjectAcl value into
// its entries. The bucket and object tables differ: "private" grants the project
// owners on a bucket but the uploading principal on an object, and
// publicReadWrite / bucketOwner* each exist for only one of them.
func predefinedACL(scope, name, number string) ([]aclEntry, bool) {
	if scope == aclScopeBucket {
		return predefinedBucketACL(name, number)
	}

	owner := newEntry("user-"+aclOwnerEmail, roleOwner)

	switch name {
	case predPrivate:
		return []aclEntry{owner}, true
	case predProjectPrivate:
		return append([]aclEntry{owner}, projectPrivateACL(number)...), true
	case predAuthenticatedRead:
		return []aclEntry{owner, newEntry(entityAllAuthenticated, roleReader)}, true
	case predPublicRead:
		return []aclEntry{owner, newEntry(entityAllUsers, roleReader)}, true
	case "bucketOwnerRead":
		return []aclEntry{owner, newEntry(projectEntity("owners", number), roleReader)}, true
	case "bucketOwnerFullControl":
		return []aclEntry{owner, newEntry(projectEntity("owners", number), roleOwner)}, true
	}

	return nil, false
}

func predefinedBucketACL(name, number string) ([]aclEntry, bool) {
	owners := newEntry(projectEntity("owners", number), roleOwner)

	switch name {
	case predPrivate:
		return []aclEntry{owners}, true
	case predProjectPrivate:
		return projectPrivateACL(number), true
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

// aclView returns the effective ACL for a scope.
func aclView(s *bucketSettings, scope string, obj *gcsObject) []aclEntry {
	switch scope {
	case aclScopeBucket:
		return s.acl
	case aclScopeDefaultObject:
		return s.defaultObjectACL
	}

	return obj.ACL
}

// readACL returns the scope's current ACL, shared and read-only. It answers 400
// when UBLA is on.
func (m *Mock) readACL(bucket, scope, object, verb string, generation *int64) ([]aclEntry, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	var obj *gcsObject

	if scope == aclScopeObject {
		if obj, ok = findGeneration(bkt, object, generation); !ok {
			return nil, noSuchObject(bucket, object)
		}
	}

	s := bkt.settings.Load()
	if s.ublaEnabled {
		return nil, ublaACLError(verb, scope)
	}

	return aclView(s, scope, obj), nil
}

func noSuchObject(bucket, object string) error {
	return cerrors.Newf(cerrors.NotFound, "No such object: %s/%s", bucket, object)
}

// editACL replaces the scope's ACL with what fn makes of a copy of the current
// one, as one step. fn also gets the settings that restrict the result.
func (m *Mock) editACL(
	ctx context.Context, bucket, scope, object, verb string, generation *int64, fn func(s *bucketSettings, cur []aclEntry) ([]aclEntry, error),
) error {
	if scope == aclScopeObject {
		return m.editObjectACL(ctx, bucket, object, verb, generation, fn)
	}

	return m.editSettings(bucket, func(s *bucketSettings) error {
		if s.ublaEnabled {
			return ublaACLError(verb, scope)
		}

		next, err := fn(s, cloneACL(aclView(s, scope, nil)))
		if err != nil {
			return err
		}

		if scope == aclScopeBucket {
			s.acl = next
		} else {
			s.defaultObjectACL = next
		}

		return nil
	})
}

func (m *Mock) editObjectACL(
	ctx context.Context, bucket, object, verb string, generation *int64, fn func(s *bucketSettings, cur []aclEntry) ([]aclEntry, error),
) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	release := m.objectOps.HoldKeys(ctx, objectOp(bucket, object))
	defer release()

	s := bkt.settings.Load()
	if s.ublaEnabled {
		return ublaACLError(verb, aclScopeObject)
	}

	apply := func(obj *gcsObject) error {
		next, err := fn(s, cloneACL(obj.ACL))
		if err != nil {
			return err
		}

		obj.ACL = next

		return nil
	}

	if generation != nil {
		current, live := bkt.objects.Get(object)
		if !live || current.Generation != *generation {
			return editArchivedACL(bkt, object, *generation, apply)
		}
	}

	found, err := bkt.objects.Mutate(object, func(p **gcsObject) error { return apply(*p) })
	if !found {
		return noSuchObject(bucket, object)
	}

	return err
}

// editArchivedACL replaces only the selected revision. The caller holds the
// object key, and the stored chain may still be in use by readers.
func editArchivedACL(bkt *bucketMeta, object string, generation int64, apply func(*gcsObject) error) error {
	found, err := bkt.versions.Mutate(object, func(chain *[]*gcsObject) error {
		for i, obj := range *chain {
			if obj.Generation != generation {
				continue
			}

			updated := obj.Clone()
			if err := apply(updated); err != nil {
				return err
			}

			next := slices.Clone(*chain)
			next[i] = updated
			*chain = next

			return nil
		}

		return noSuchObject(bkt.Name, object)
	})
	if !found {
		return noSuchObject(bkt.Name, object)
	}

	return err
}

// ListACLGCS returns the scope's ACL entries as a JSON array.
func (m *Mock) ListACLGCS(_ context.Context, bucket, scope, object string) ([]byte, error) {
	acl, err := m.readACL(bucket, scope, object, "list", nil)
	if err != nil {
		return nil, err
	}

	return json.Marshal(cloneACL(acl))
}

// ListObjectACLGCS returns the ACL entries of one generation of an object (live,
// noncurrent or soft-deleted) as a JSON array.
//
//cloudemu:name ListACLGCS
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

	if bkt.settings.Load().ublaEnabled {
		return nil, ublaACLError("list", aclScopeObject)
	}

	return json.Marshal(cloneACL(obj.ACL))
}

// GetACLGCS returns one entry by entity, or NotFound.
func (m *Mock) GetACLGCS(_ context.Context, bucket, scope, object, entity string) ([]byte, error) {
	return m.getACL(bucket, scope, object, entity, nil)
}

// GetObjectACLGCS reads one entry of a specific object generation.
//
//cloudemu:name GetACLGCS
func (m *Mock) GetObjectACLGCS(_ context.Context, bucket, object, entity string, generation int64) ([]byte, error) {
	return m.getACL(bucket, aclScopeObject, object, entity, &generation)
}

func (m *Mock) getACL(bucket, scope, object, entity string, generation *int64) ([]byte, error) {
	acl, err := m.readACL(bucket, scope, object, "get", generation)
	if err != nil {
		return nil, err
	}

	for _, e := range acl {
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
func (m *Mock) SetACLGCS(ctx context.Context, bucket, scope, object, mode string, entry []byte) ([]byte, error) {
	return m.setACL(ctx, bucket, scope, object, mode, nil, entry)
}

// SetObjectACLGCS writes an entry on the selected object generation.
//
//cloudemu:name SetACLGCS
func (m *Mock) SetObjectACLGCS(ctx context.Context, bucket, object, mode string, generation int64, entry []byte) ([]byte, error) {
	return m.setACL(ctx, bucket, aclScopeObject, object, mode, &generation, entry)
}

func (m *Mock) setACL(ctx context.Context, bucket, scope, object, mode string, generation *int64, entry []byte) ([]byte, error) {
	var in aclEntry
	if err := json.Unmarshal(entry, &in); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	if err := checkEntry(scope, &in, mode != aclModePatch); err != nil {
		return nil, err
	}

	var out aclEntry

	named := []aclEntry{newEntry(in.Entity, in.Role)}
	m.numberEntities(named)

	err := m.editACL(ctx, bucket, scope, object, mode, generation, func(s *bucketSettings, cur []aclEntry) ([]aclEntry, error) {
		idx := slices.IndexFunc(cur, func(e aclEntry) bool { return e.Entity == in.Entity })

		// Insert, update and patch all upsert, as real GCS does: the Go client's
		// ACLHandle.Set is an update on an entity that does not exist yet.
		role := in.Role
		if idx >= 0 && role == "" {
			role = cur[idx].Role
		}

		if role == "" {
			return nil, cerrors.New(cerrors.InvalidArgument, "Required: role")
		}

		out = named[0]
		out.Role = role

		if err := publicACLBlocked(s, []aclEntry{out}); err != nil {
			return nil, err
		}

		if idx < 0 {
			return append(cur, out), nil
		}

		cur[idx] = out

		return cur, nil
	})
	if err != nil {
		return nil, err
	}

	return json.Marshal(out)
}

// ReplaceACLGCS overwrites the scope's whole ACL, as a buckets.insert or
// objects.insert body carrying `acl` / `defaultObjectAcl` does.
func (m *Mock) ReplaceACLGCS(ctx context.Context, bucket, scope, object string, entries []byte) error {
	var in []aclEntry
	if err := json.Unmarshal(entries, &in); err != nil {
		return cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	out, err := buildACL(scope, in)
	if err != nil {
		return err
	}

	m.numberEntities(out)

	return m.replaceACL(ctx, bucket, scope, object, out)
}

// replaceACL stores entries as the scope's whole ACL.
func (m *Mock) replaceACL(ctx context.Context, bucket, scope, object string, entries []aclEntry) error {
	return m.editACL(ctx, bucket, scope, object, aclModeInsert, nil, func(s *bucketSettings, _ []aclEntry) ([]aclEntry, error) {
		if err := publicACLBlocked(s, entries); err != nil {
			return nil, err
		}

		return entries, nil
	})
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
func (m *Mock) DeleteACLGCS(ctx context.Context, bucket, scope, object, entity string) error {
	return m.deleteACL(ctx, bucket, scope, object, entity, nil)
}

// DeleteObjectACLGCS removes an entry from the selected object generation.
//
//cloudemu:name DeleteACLGCS
func (m *Mock) DeleteObjectACLGCS(ctx context.Context, bucket, object, entity string, generation int64) error {
	return m.deleteACL(ctx, bucket, aclScopeObject, object, entity, &generation)
}

func (m *Mock) deleteACL(ctx context.Context, bucket, scope, object, entity string, generation *int64) error {
	return m.editACL(ctx, bucket, scope, object, "delete", generation, func(_ *bucketSettings, cur []aclEntry) ([]aclEntry, error) {
		idx := slices.IndexFunc(cur, func(e aclEntry) bool { return e.Entity == entity })
		if idx < 0 {
			return nil, cerrors.Newf(cerrors.NotFound, "No such entity: %s", entity)
		}

		return slices.DeleteFunc(cur, func(e aclEntry) bool { return e.Entity == entity }), nil
	})
}

// ValidatePredefinedACLGCS checks, without writing anything, that predefined is a
// known value for the scope and that the bucket exists and accepts legacy ACLs.
func (m *Mock) ValidatePredefinedACLGCS(_ context.Context, bucket, scope, predefined string) error {
	if _, ok := predefinedACL(scope, predefined, ""); !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid Value: %s", predefined)
	}

	s, err := m.settingsOf(bucket)
	if err != nil {
		return err
	}

	if s.ublaEnabled {
		return ublaACLError(aclModeInsert, scope)
	}

	return nil
}

// ApplyPredefinedACLGCS replaces the scope's ACL with a predefined set.
func (m *Mock) ApplyPredefinedACLGCS(ctx context.Context, bucket, scope, object, predefined string) error {
	project, err := m.BucketProject(ctx, bucket)
	if err != nil {
		return err
	}

	entries, ok := predefinedACL(scope, predefined, m.projectNumber(project))
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid Value: %s", predefined)
	}

	return m.replaceACL(ctx, bucket, scope, object, entries)
}

// newObjectACL computes the ACL a freshly written object starts with: the
// caller's predefinedAcl or explicit acl when given, else a snapshot of the
// bucket's default object ACL taken now. A bucket with UBLA enabled has no
// legacy ACLs, so an explicit ACL request is rejected and nothing is stored.
func (*Mock) newObjectACL(bkt *bucketMeta, attrs *driver.GCSObjectAttrs, named namedACL) ([]aclEntry, error) {
	s := bkt.settings.Load()
	requested := asksForACL(attrs)

	if s.ublaEnabled {
		if requested {
			return nil, ublaACLError("insert", aclScopeObject)
		}

		return nil, nil
	}

	if !requested {
		return cloneACL(s.defaultObjectACL), nil
	}

	if named.err != nil {
		return nil, named.err
	}

	if err := publicACLBlocked(s, named.entries); err != nil {
		return nil, err
	}

	return named.entries, nil
}

// namedACL is the ACL a write asks for, built before the write takes the object
// so that no project is looked up while it holds it.
type namedACL struct {
	entries []aclEntry
	err     error
}

func asksForACL(attrs *driver.GCSObjectAttrs) bool {
	return attrs.PredefinedACL != "" || len(attrs.ACLJSON) > 0
}

func (m *Mock) buildNamedACL(bkt *bucketMeta, attrs *driver.GCSObjectAttrs) namedACL {
	if !asksForACL(attrs) {
		return namedACL{}
	}

	entries, err := requestedObjectACL(attrs, m.projectNumber(bkt.Project))
	m.numberEntities(entries)

	return namedACL{entries: entries, err: err}
}

func requestedObjectACL(attrs *driver.GCSObjectAttrs, number string) ([]aclEntry, error) {
	if attrs.PredefinedACL != "" {
		entries, ok := predefinedACL(aclScopeObject, attrs.PredefinedACL, number)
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
