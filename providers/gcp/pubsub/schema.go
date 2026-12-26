package pubsub

import (
	"context"
	"fmt"
	"hash/crc32"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/internal/pubsubschema"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	schemaTypeAvro     = "AVRO"
	schemaTypeProtobuf = "PROTOCOL_BUFFER"

	encodingBinary = "BINARY"
	encodingJSON   = "JSON"
)

// schemaRevision is one committed revision of a schema.
type schemaRevision struct {
	ID string `json:"id"`
	// Seq is the position in the schema's history, counting deleted revisions.
	Seq        int       `json:"seq,omitempty"`
	Type       string    `json:"type"`
	Definition string    `json:"definition"`
	CreateTime time.Time `json:"createTime"`
}

// schemaRecord is a schema and its revision history; the last entry is current.
// The slice and the map are replaced, never changed in place, because readers
// share them.
type schemaRecord struct {
	ID        string           `json:"-"` // the local part of the store key
	Revisions []schemaRevision `json:"revisions"`
	Counter   int              `json:"counter"`
	// Deleted maps a deleted revision's id to its seq: a topic's revision range
	// may still name it.
	Deleted map[string]int    `json:"deleted,omitempty"`
	IAM     *driver.GCPPolicy `json:"iam,omitempty"`
}

// ValidateSchema checks a schema's type and definition.
func (*Mock) ValidateSchema(typ, definition string) error {
	def := strings.TrimSpace(definition)
	if def == "" {
		return cerrors.New(cerrors.InvalidArgument, "Schema definition must not be empty.")
	}

	switch typ {
	case schemaTypeAvro:
		if _, err := pubsubschema.ParseAvro(def); err != nil {
			return cerrors.New(cerrors.InvalidArgument, "Invalid Avro schema: "+err.Error())
		}
	case schemaTypeProtobuf:
		if !strings.Contains(def, "message") {
			return cerrors.New(cerrors.InvalidArgument, "Invalid protocol buffer schema: no message definition found.")
		}
	default:
		return cerrors.New(cerrors.InvalidArgument, "Schema type must be one of AVRO or PROTOCOL_BUFFER.")
	}

	return nil
}

// CreateSchema stores a new schema with its first revision.
func (m *Mock) CreateSchema(ctx context.Context, id, typ, definition string) (*driver.GCPSchema, error) {
	if err := m.ValidateSchema(typ, definition); err != nil {
		return nil, err
	}

	key := m.nativeKey(ctx, id)
	rec := schemaRecord{ID: id}
	rev := rec.addRevision(m.nativeNow(), key, typ, definition)

	if !m.schemas.SetIfAbsent(key, rec) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "schema %s already exists", id)
	}

	return rev, nil
}

// addRevision appends a revision and returns it.
func (r *schemaRecord) addRevision(now time.Time, key, typ, def string) *driver.GCPSchema {
	r.Counter++
	rev := schemaRevision{
		ID:         fmt.Sprintf("%08x", crc32.ChecksumIEEE(fmt.Appendf(nil, "%s/%d", key, r.Counter))),
		Seq:        r.Counter,
		Type:       typ,
		Definition: def,
		CreateTime: now,
	}
	r.Revisions = append(slices.Clone(r.Revisions), rev)

	return r.view(&rev)
}

func (r *schemaRecord) view(rev *schemaRevision) *driver.GCPSchema {
	return &driver.GCPSchema{
		ID: r.ID, Type: rev.Type, Definition: rev.Definition, RevisionID: rev.ID, RevisionCreateTime: rev.CreateTime,
	}
}

func (r *schemaRecord) current() *schemaRevision { return &r.Revisions[len(r.Revisions)-1] }

// revision returns the index of the revision with the given id, or -1.
func (r *schemaRecord) revision(id string) int {
	return slices.IndexFunc(r.Revisions, func(rev schemaRevision) bool { return rev.ID == id })
}

// lookupSchema resolves name in project. The name may carry an
// @revisionId suffix; without one it is the current revision.
func (m *Mock) lookupSchema(project, name string) (*driver.GCPSchema, bool) {
	id, revID, _ := strings.Cut(name, "@")

	rec, ok := m.schemas.Get(projectctx.Key(project, id))
	if !ok {
		return nil, false
	}

	if revID == "" {
		return rec.view(rec.current()), true
	}

	idx := rec.revision(revID)
	if idx < 0 {
		return nil, false
	}

	return rec.view(&rec.Revisions[idx]), true
}

// GetSchema returns the current revision of a schema, or the one name carries.
func (m *Mock) GetSchema(ctx context.Context, name string) (*driver.GCPSchema, error) {
	s, ok := m.lookupSchema(m.nativeProject(ctx), name)
	if !ok {
		return nil, schemaNotFound(name)
	}

	return s, nil
}

func schemaNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "schema %s not found", name)
}

// ListSchemas returns the current revision of every schema of the project.
func (m *Mock) ListSchemas(ctx context.Context) ([]driver.GCPSchema, error) {
	project := m.nativeProject(ctx)

	var out []driver.GCPSchema

	for key, rec := range m.schemas.All() {
		if p, _, _ := projectctx.Split(key); p == project {
			out = append(out, *rec.view(rec.current()))
		}
	}

	slices.SortFunc(out, func(a, b driver.GCPSchema) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}

// DeleteSchema deletes a schema with all its revisions.
func (m *Mock) DeleteSchema(ctx context.Context, id string) error {
	if !m.schemas.Delete(m.nativeKey(ctx, id)) {
		return schemaNotFound(id)
	}

	return nil
}

// CommitSchema adds a revision of the schema's own type.
func (m *Mock) CommitSchema(ctx context.Context, id, typ, definition string) (*driver.GCPSchema, error) {
	if err := m.ValidateSchema(typ, definition); err != nil {
		return nil, err
	}

	key := m.nativeKey(ctx, id)

	var rev *driver.GCPSchema

	found, err := m.schemas.Mutate(key, func(rec *schemaRecord) error {
		if rec.current().Type != typ {
			return cerrors.New(cerrors.InvalidArgument, "The type of a schema cannot be changed by a commit.")
		}

		rev = rec.addRevision(m.nativeNow(), key, typ, definition)

		return nil
	})
	if !found {
		return nil, schemaNotFound(id)
	}

	return rev, err
}

// RollbackSchema creates a new revision copying the named earlier revision.
func (m *Mock) RollbackSchema(ctx context.Context, id, revisionID string) (*driver.GCPSchema, error) {
	if revisionID == "" {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"revisionId is required: it must name the revision of schema %s to roll back to", id)
	}

	key := m.nativeKey(ctx, id)

	var rev *driver.GCPSchema

	found, err := m.schemas.Mutate(key, func(rec *schemaRecord) error {
		idx := rec.revision(revisionID)
		if idx < 0 {
			return revisionNotFound(id, revisionID)
		}

		src := rec.Revisions[idx]
		rev = rec.addRevision(m.nativeNow(), key, src.Type, src.Definition)

		return nil
	})
	if !found {
		return nil, revisionNotFound(id, revisionID)
	}

	return rev, err
}

func revisionNotFound(id, revisionID string) error {
	return cerrors.Newf(cerrors.NotFound, "schema revision %s@%s not found", id, revisionID)
}

// ListSchemaRevisions returns the revisions of a schema, newest first.
func (m *Mock) ListSchemaRevisions(ctx context.Context, id string) ([]driver.GCPSchema, error) {
	rec, ok := m.schemas.Get(m.nativeKey(ctx, id))
	if !ok {
		return nil, schemaNotFound(id)
	}

	out := make([]driver.GCPSchema, 0, len(rec.Revisions))
	for i := len(rec.Revisions) - 1; i >= 0; i-- {
		out = append(out, *rec.view(&rec.Revisions[i]))
	}

	return out, nil
}

// DeleteSchemaRevision removes the revision named by schema@revisionId, or by
// revisionID when the name carries none. The only remaining revision cannot be
// deleted (delete the schema instead).
func (m *Mock) DeleteSchemaRevision(ctx context.Context, name, revisionID string) (*driver.GCPSchema, error) {
	id, revID, _ := strings.Cut(name, "@")
	if revID == "" {
		revID = revisionID
	}

	if revID == "" {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid schema revision name %s: it must include a revision ID, such as %s@c7cfa2a8", name, id)
	}

	var deleted *driver.GCPSchema

	found, err := m.schemas.Mutate(m.nativeKey(ctx, id), func(rec *schemaRecord) error {
		idx := rec.revision(revID)
		if idx < 0 {
			return revisionNotFound(id, revID)
		}

		if len(rec.Revisions) == 1 {
			return cerrors.New(cerrors.FailedPrecondition,
				"cannot delete the only revision of a schema; delete the schema instead")
		}

		gone := rec.Revisions[idx]
		deleted = rec.view(&gone)

		dead := make(map[string]int, len(rec.Deleted))
		for k, seq := range rec.Deleted {
			dead[k] = seq
		}

		dead[revID] = gone.Seq
		rec.Deleted = dead
		rec.Revisions = slices.Delete(slices.Clone(rec.Revisions), idx, idx+1)

		return nil
	})
	if !found {
		return nil, revisionNotFound(id, revID)
	}

	return deleted, err
}

// GetSchemaPolicy returns the IAM policy of a schema, nil when none was set.
func (m *Mock) GetSchemaPolicy(ctx context.Context, id string) (*driver.GCPPolicy, error) {
	rec, ok := m.schemas.Get(m.nativeKey(ctx, id))
	if !ok {
		return nil, schemaNotFound(id)
	}

	return copyPolicy(rec.IAM), nil
}

// SetSchemaPolicy replaces the IAM policy of a schema.
func (m *Mock) SetSchemaPolicy(ctx context.Context, id string, policy *driver.GCPPolicy) error {
	ok := m.schemas.Update(m.nativeKey(ctx, id), func(rec schemaRecord) schemaRecord {
		rec.IAM = copyPolicy(policy)

		return rec
	})
	if !ok {
		return schemaNotFound(id)
	}

	return nil
}

// restoredSchemas prepares saved schemas for the store: the ID comes from the
// key, and state saved before revisions carried a seq is in commit order.
func restoredSchemas(saved map[string]schemaRecord) map[string]schemaRecord {
	out := make(map[string]schemaRecord, len(saved))

	for key, rec := range saved {
		if len(rec.Revisions) == 0 {
			continue
		}

		_, rec.ID, _ = projectctx.Split(key)

		for i := range rec.Revisions {
			if rec.Revisions[i].Seq == 0 {
				rec.Revisions[i].Seq = i + 1
			}
		}

		out[key] = rec
	}

	return out
}
