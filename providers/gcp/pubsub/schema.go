package pubsub

import (
	"context"
	"fmt"
	"hash/crc32"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/avro"
	"github.com/stackshy/cloudemu/v2/internal/pubsublimits"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.PubSubSchemas = (*Mock)(nil)

const (
	// deletedSchemaName is the schema a topic reports after its schema is
	// deleted.
	deletedSchemaName = "_deleted-schema_"

	encodingUnspecified = "ENCODING_UNSPECIFIED"
)

// schemaRevision is one committed revision of a schema.
type schemaRevision struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	Definition string    `json:"definition"`
	CreateTime time.Time `json:"createTime"`
}

// schemaState is a schema and its revision history; the last entry is current.
type schemaState struct {
	Revisions []schemaRevision `json:"revisions"`
	// Counter counts every revision ever made, so ids do not repeat.
	Counter int `json:"counter"`
}

// schemaKey is the store key of a schema reference: a full name keeps its own
// project, a short one is in project.
func schemaKey(project, ref string) string {
	if p := scope.FromPath(ref); p != "" {
		project = p
	}

	return scope.Key(project, shortName(ref))
}

func schemaNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "schema %s not found", name)
}

func invalidArg(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// ValidateSchema checks a schema's type and definition. Protocol buffer
// definitions are not compiled.
func (*Mock) ValidateSchema(_ context.Context, def driver.PubSubSchemaDefinition) error {
	return checkDefinition(def)
}

func checkDefinition(def driver.PubSubSchemaDefinition) error {
	text := strings.TrimSpace(def.Definition)
	if text == "" {
		return invalidArg("Schema definition must not be empty.")
	}

	switch def.Type {
	case driver.PubSubSchemaAvro:
		if _, err := avro.Parse(text); err != nil {
			return invalidArg("Invalid Avro schema: %v", err)
		}
	case driver.PubSubSchemaProtobuf:
		if !strings.Contains(text, "message") {
			return invalidArg("Invalid protocol buffer schema: no message definition found.")
		}
	default:
		return invalidArg("Schema type must be one of AVRO or PROTOCOL_BUFFER.")
	}

	return nil
}

// ValidateMessage checks a message against a stored schema or a definition.
// Messages of protocol buffer schemas are not checked.
func (m *Mock) ValidateMessage(ctx context.Context, in driver.PubSubMessageValidation) error {
	if in.Encoding != driver.PubSubEncodingJSON && in.Encoding != driver.PubSubEncodingBinary {
		return invalidArg("encoding must be JSON or BINARY")
	}

	def := in.Definition

	if in.Schema != "" {
		s, err := m.schemaAt(m.project(ctx), in.Schema)
		if err != nil {
			return err
		}

		def = driver.PubSubSchemaDefinition{Type: s.Type, Definition: s.Definition}
	} else if err := checkDefinition(def); err != nil {
		return err
	}

	if def.Type != driver.PubSubSchemaAvro {
		return nil
	}

	schema, err := avro.Parse(def.Definition)
	if err != nil {
		return invalidArg("Invalid Avro schema: %v", err)
	}

	if !conforms([]*avro.Schema{schema}, in.Message, in.Encoding == driver.PubSubEncodingBinary) {
		return invalidArg("The message does not conform to the schema.")
	}

	return nil
}

// CreateSchema creates a schema with its first revision.
func (m *Mock) CreateSchema(ctx context.Context, name string, def driver.PubSubSchemaDefinition) (*driver.PubSubSchema, error) {
	if err := pubsublimits.CheckID("schema", name); err != nil {
		return nil, err
	}

	if err := checkDefinition(def); err != nil {
		return nil, err
	}

	key := scope.Key(m.project(ctx), name)
	st := &schemaState{}
	out := st.add(key, def, m.opts.Clock.Now())

	if !m.schemas.SetIfAbsent(key, st) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "schema %s already exists", name)
	}

	return out, nil
}

// add appends a revision and returns it.
func (st *schemaState) add(key string, def driver.PubSubSchemaDefinition, now time.Time) *driver.PubSubSchema {
	st.Counter++
	st.Revisions = append(st.Revisions, schemaRevision{
		ID:   fmt.Sprintf("%08x", crc32.ChecksumIEEE(fmt.Appendf(nil, "%s/%d", key, st.Counter))),
		Type: def.Type, Definition: def.Definition, CreateTime: now.UTC(),
	})

	return st.at(key, len(st.Revisions)-1)
}

func (st *schemaState) at(key string, i int) *driver.PubSubSchema {
	project, name, _ := scope.Split(key)
	rev := &st.Revisions[i]

	return &driver.PubSubSchema{
		Project: project, Name: name, Type: rev.Type, Definition: rev.Definition,
		RevisionID: rev.ID, RevisionCreateTime: rev.CreateTime,
	}
}

// find is the index of a revision, -1 when there is none.
func (st *schemaState) find(revisionID string) int {
	return slices.IndexFunc(st.Revisions, func(r schemaRevision) bool { return r.ID == revisionID })
}

// GetSchema returns a schema at its current revision, or at the one named after
// an @.
func (m *Mock) GetSchema(ctx context.Context, name string) (*driver.PubSubSchema, error) {
	return m.schemaAt(m.project(ctx), name)
}

// schemaAt is GetSchema for a short name in project or a full name.
func (m *Mock) schemaAt(project, name string) (*driver.PubSubSchema, error) {
	id, revisionID, _ := strings.Cut(name, "@")
	key := schemaKey(project, id)

	st, ok := m.schemas.Get(key)
	if !ok {
		return nil, schemaNotFound(name)
	}

	i := len(st.Revisions) - 1
	if revisionID != "" {
		i = st.find(revisionID)
	}

	if i < 0 {
		return nil, schemaNotFound(name)
	}

	return st.at(key, i), nil
}

// ListSchemas returns the current revision of every schema in the project, by
// name.
func (m *Mock) ListSchemas(ctx context.Context) ([]driver.PubSubSchema, error) {
	project := m.project(ctx)

	var out []driver.PubSubSchema

	for key, st := range m.schemas.All() {
		if p, _, _ := scope.Split(key); p == project {
			out = append(out, *st.at(key, len(st.Revisions)-1))
		}
	}

	slices.SortFunc(out, func(a, b driver.PubSubSchema) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// CommitSchema adds a revision to a schema.
func (m *Mock) CommitSchema(ctx context.Context, name string, def driver.PubSubSchemaDefinition) (*driver.PubSubSchema, error) {
	if err := checkDefinition(def); err != nil {
		return nil, err
	}

	return m.changeSchema(ctx, name, func(key string, st *schemaState) (*driver.PubSubSchema, error) {
		if st.Revisions[len(st.Revisions)-1].Type != def.Type {
			return nil, invalidArg("The type of a schema cannot be changed by a commit.")
		}

		return st.add(key, def, m.opts.Clock.Now()), nil
	})
}

// ListSchemaRevisions returns the revisions of a schema, newest first.
func (m *Mock) ListSchemaRevisions(ctx context.Context, name string) ([]driver.PubSubSchema, error) {
	key := scope.Key(m.project(ctx), name)

	st, ok := m.schemas.Get(key)
	if !ok {
		return nil, schemaNotFound(name)
	}

	out := make([]driver.PubSubSchema, 0, len(st.Revisions))
	for i := range slices.Backward(st.Revisions) {
		out = append(out, *st.at(key, i))
	}

	return out, nil
}

// RollbackSchema commits an earlier revision again.
func (m *Mock) RollbackSchema(ctx context.Context, name, revisionID string) (*driver.PubSubSchema, error) {
	return m.changeRevision(ctx, name, revisionID, func(key string, st *schemaState, i int) (*driver.PubSubSchema, error) {
		def := driver.PubSubSchemaDefinition{Type: st.Revisions[i].Type, Definition: st.Revisions[i].Definition}

		return st.add(key, def, m.opts.Clock.Now()), nil
	})
}

// DeleteSchemaRevision deletes one revision of a schema that has more.
func (m *Mock) DeleteSchemaRevision(ctx context.Context, name, revisionID string) (*driver.PubSubSchema, error) {
	return m.changeRevision(ctx, name, revisionID, func(key string, st *schemaState, i int) (*driver.PubSubSchema, error) {
		if len(st.Revisions) == 1 {
			return nil, cerrors.New(cerrors.FailedPrecondition,
				"cannot delete the only revision of a schema; delete the schema instead")
		}

		st.Revisions = slices.Delete(st.Revisions, i, i+1)

		return st.at(key, len(st.Revisions)-1), nil
	})
}

// changeSchema runs fn on a schema under the store's lock.
func (m *Mock) changeSchema(
	ctx context.Context, name string, fn func(key string, st *schemaState) (*driver.PubSubSchema, error),
) (out *driver.PubSubSchema, err error) {
	key := scope.Key(m.project(ctx), name)

	found, err := m.schemas.Mutate(key, func(st **schemaState) error {
		var ferr error

		out, ferr = fn(key, *st)

		return ferr
	})
	if !found {
		return nil, schemaNotFound(name)
	}

	return out, err
}

// changeRevision is changeSchema for a call that names a revision.
func (m *Mock) changeRevision(
	ctx context.Context, name, revisionID string, fn func(key string, st *schemaState, i int) (*driver.PubSubSchema, error),
) (*driver.PubSubSchema, error) {
	out, err := m.changeSchema(ctx, name, func(key string, st *schemaState) (*driver.PubSubSchema, error) {
		i := st.find(revisionID)
		if i < 0 {
			return nil, schemaNotFound(name)
		}

		return fn(key, st, i)
	})
	if cerrors.IsNotFound(err) {
		return nil, cerrors.Newf(cerrors.NotFound, "schema revision %s@%s not found", name, revisionID)
	}

	return out, err
}

// DeleteSchema deletes a schema and marks it deleted on the topics that use it.
func (m *Mock) DeleteSchema(ctx context.Context, name string) error {
	key := scope.Key(m.project(ctx), name)

	// No topic may take up the schema between the delete and the marking.
	m.schemaUse.Lock()
	defer m.schemaUse.Unlock()

	if !m.schemas.Delete(key) {
		return schemaNotFound(name)
	}

	for _, qd := range m.queues.All() {
		if err := qd.topic.Mutate(forgetSchema(scope.FromPath(qd.info.URL), key)); err != nil {
			return err
		}
	}

	return nil
}

// checkSchemaSettings checks that a topic's schema and its revisions exist.
func (m *Mock) checkSchemaSettings(project string, s *driver.PubSubSchemaSettings) error {
	if s == nil || s.Schema == "" {
		return nil
	}

	switch s.Encoding {
	case "", encodingUnspecified, driver.PubSubEncodingJSON, driver.PubSubEncodingBinary:
	default:
		return invalidArg("schemaSettings.encoding must be JSON or BINARY")
	}

	st, ok := m.schemas.Get(schemaKey(project, s.Schema))
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "Schema not found: %s", s.Schema)
	}

	first, last, ok := st.accepted(s)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "Schema revision not found for %s", s.Schema)
	}

	if first > last {
		return invalidArg("schemaSettings.firstRevisionId must not be newer than lastRevisionId")
	}

	return nil
}

// accepted returns the indices of the first and last revision a topic allows,
// with ok false when a revision it names does not exist.
func (st *schemaState) accepted(s *driver.PubSubSchemaSettings) (first, last int, ok bool) {
	last = len(st.Revisions) - 1

	if s.FirstRevisionID != "" {
		first = st.find(s.FirstRevisionID)
	}

	if s.LastRevisionID != "" {
		last = st.find(s.LastRevisionID)
	}

	return first, last, first >= 0 && last >= 0
}

// checkConforms rejects messages that match no accepted Avro revision of the
// topic's schema. Protocol buffer schemas are not checked.
func (m *Mock) checkConforms(project string, s *driver.PubSubSchemaSettings, msgs []driver.PubSubMessage) error {
	if s == nil || s.Schema == "" {
		return nil
	}

	if s.Schema == deletedSchemaName {
		return cerrors.New(cerrors.FailedPrecondition, "the topic's schema has been deleted")
	}

	st, ok := m.schemas.Get(schemaKey(project, s.Schema))
	if !ok {
		return nil
	}

	first, last, ok := st.accepted(s)
	if !ok {
		return cerrors.New(cerrors.FailedPrecondition, "a schema revision the topic is pinned to has been deleted")
	}

	revisions := parseRevisions(st.Revisions[first : last+1])
	if len(revisions) == 0 {
		return nil
	}

	for i := range msgs {
		if !conforms(revisions, []byte(msgs[i].Data), s.Encoding == driver.PubSubEncodingBinary) {
			return invalidArg("Request contains an invalid argument: the message does not conform to the schema %s", s.Schema)
		}
	}

	return nil
}

func parseRevisions(revs []schemaRevision) []*avro.Schema {
	var out []*avro.Schema

	for i := range revs {
		if revs[i].Type != driver.PubSubSchemaAvro {
			continue
		}

		if s, err := avro.Parse(revs[i].Definition); err == nil {
			out = append(out, s)
		}
	}

	return out
}

func conforms(revisions []*avro.Schema, data []byte, binary bool) bool {
	return slices.ContainsFunc(revisions, func(s *avro.Schema) bool {
		if binary {
			return s.MatchBinary(data)
		}

		return s.MatchJSON(data)
	})
}
