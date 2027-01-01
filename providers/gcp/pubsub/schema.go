package pubsub

import (
	"context"
	"encoding/base64"
	"fmt"
	"hash/crc32"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/avro"
	"github.com/stackshy/cloudemu/v2/internal/protoschema"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.PubSubSchemas = (*Mock)(nil)

const (
	// deletedSchemaName is the schema a topic reports after its schema is
	// deleted.
	deletedSchemaName = "_deleted-schema_"

	encodingUnspecified = "ENCODING_UNSPECIFIED"
	encodingBinary      = "BINARY"
	encodingJSON        = "JSON"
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

// schemaState is a schema and its revision history; the last entry is current.
type schemaState struct {
	Revisions []schemaRevision `json:"revisions"`
	// Counter counts every revision ever made, so ids do not repeat.
	Counter int `json:"counter"`
	// Deleted maps a deleted revision's id to its seq: a topic's revision range
	// may still name it.
	Deleted map[string]int          `json:"deleted,omitempty"`
	IAM     *driver.PubSubIAMPolicy `json:"iam,omitempty"`
}

// schemaKey is the store key of a schema reference: a full name keeps its own
// project, a short one is in project.
func (m *Mock) schemaKey(project, ref string) string {
	return scope.Key(m.resourceRef(project, ref))
}

func schemaNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "schema %s not found", name)
}

func invalidArg(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// ValidateSchema checks a schema's type and definition.
func (*Mock) ValidateSchema(_ context.Context, def driver.PubSubSchemaDefinition) error {
	return checkDefinition(def)
}

func checkDefinition(def driver.PubSubSchemaDefinition) error {
	// The parsers get the definition as it is stored, so a revision that is
	// accepted here can also be parsed on publish.
	if strings.TrimSpace(def.Definition) == "" {
		return invalidArg("Schema definition must not be empty.")
	}

	switch def.Type {
	case driver.PubSubSchemaAvro:
		if _, err := avro.Parse(def.Definition); err != nil {
			return invalidArg("Invalid Avro schema: %v", err)
		}
	case driver.PubSubSchemaProtobuf:
		if _, err := protoschema.Parse(def.Definition); err != nil {
			return invalidArg("Invalid protocol buffer schema: %v", err)
		}
	default:
		return invalidArg("Schema type must be one of AVRO or PROTOCOL_BUFFER.")
	}

	return nil
}

// CreateSchema creates a schema with its first revision.
func (m *Mock) CreateSchema(ctx context.Context, name string, def driver.PubSubSchemaDefinition) (*driver.PubSubSchema, error) {
	if err := checkID("schema", name); err != nil {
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
		Seq:  st.Counter,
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
	id, revisionID, _ := strings.Cut(name, "@")
	key := scope.Key(m.project(ctx), id)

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
	if revisionID == "" {
		return nil, invalidArg("revisionId is required: it must name the revision of schema %s to roll back to", name)
	}

	return m.changeRevision(ctx, name, revisionID, func(key string, st *schemaState, i int) (*driver.PubSubSchema, error) {
		def := driver.PubSubSchemaDefinition{Type: st.Revisions[i].Type, Definition: st.Revisions[i].Definition}

		return st.add(key, def, m.opts.Clock.Now()), nil
	})
}

// DeleteSchemaRevision deletes the revision named by schema@revisionId, or by
// revisionID when the name carries none, and returns the current revision. The
// only remaining revision cannot be deleted.
func (m *Mock) DeleteSchemaRevision(ctx context.Context, name, revisionID string) (*driver.PubSubSchema, error) {
	_, current, err := m.deleteRevision(ctx, name, revisionID)

	return current, err
}

// RemoveSchemaRevision is DeleteSchemaRevision answering with the deleted
// revision, as the REST deleteRevision does.
// https://cloud.google.com/pubsub/docs/delete-schema-revision
//
//cloudemu:name DeleteSchemaRevision
func (m *Mock) RemoveSchemaRevision(ctx context.Context, name, revisionID string) (*driver.PubSubSchema, error) {
	deleted, _, err := m.deleteRevision(ctx, name, revisionID)

	return deleted, err
}

func (m *Mock) deleteRevision(
	ctx context.Context, name, revisionID string,
) (deleted, current *driver.PubSubSchema, err error) {
	id, revID, _ := strings.Cut(name, "@")
	if revID == "" {
		revID = revisionID
	}

	if revID == "" {
		return nil, nil, invalidArg("Invalid schema revision name %s: it must include a revision ID, such as %s@c7cfa2a8", name, id)
	}

	current, err = m.changeRevision(ctx, id, revID, func(key string, st *schemaState, i int) (*driver.PubSubSchema, error) {
		if len(st.Revisions) == 1 {
			return nil, cerrors.New(cerrors.FailedPrecondition,
				"cannot delete the only revision of a schema; delete the schema instead")
		}

		gone := st.Revisions[i]
		deleted = st.at(key, i)

		dead := maps.Clone(st.Deleted)
		if dead == nil {
			dead = make(map[string]int, 1)
		}

		dead[revID] = gone.Seq
		st.Deleted = dead
		st.Revisions = slices.Delete(st.Revisions, i, i+1)

		return st.at(key, len(st.Revisions)-1), nil
	})
	if err != nil {
		return nil, nil, err
	}

	return deleted, current, nil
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
		if err := qd.topic.Mutate(m.forgetSchema(scope.FromPath(qd.info.URL), key)); err != nil {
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
	case "", encodingUnspecified, encodingJSON, encodingBinary:
	default:
		return invalidArg("schemaSettings.encoding must be JSON or BINARY")
	}

	st, ok := m.schemas.Get(m.schemaKey(project, s.Schema))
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

// GetSchemaIAMPolicy returns the policy of a schema, an empty one when none was
// set.
func (m *Mock) GetSchemaIAMPolicy(ctx context.Context, name string) (*driver.PubSubIAMPolicy, error) {
	st, ok := m.schemas.Get(scope.Key(m.project(ctx), name))
	if !ok {
		return nil, schemaNotFound(name)
	}

	return currentPolicy(st.IAM), nil
}

// SetSchemaIAMPolicy replaces the policy of a schema, under the etag rule of
// SetTopicIAMPolicy.
func (m *Mock) SetSchemaIAMPolicy(
	ctx context.Context, name string, policy *driver.PubSubIAMPolicy,
) (*driver.PubSubIAMPolicy, error) {
	key := scope.Key(m.project(ctx), name)

	var out *driver.PubSubIAMPolicy

	found, err := m.schemas.Mutate(key, func(st **schemaState) error {
		next, err := nextPolicy((*st).IAM, policy)
		if err != nil {
			return err
		}

		(*st).IAM, out = next, next.Clone()

		return nil
	})
	if !found {
		return nil, schemaNotFound(name)
	}

	return out, err
}

// accepted returns the indices of the first and last live revision a topic
// names, with ok false when a revision it names does not exist.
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

// revisionSeq returns the sequence number of a live or deleted revision.
func (st *schemaState) revisionSeq(id string) (seq int, ok bool) {
	if i := st.find(id); i >= 0 {
		return st.Revisions[i].Seq, true
	}

	seq, ok = st.Deleted[id]

	return seq, ok
}

// rangeRevisions returns the live revisions left within the topic's revision
// range. ok is false when a bound names a revision that never existed.
func (st *schemaState) rangeRevisions(s *driver.PubSubSchemaSettings) (revs []schemaRevision, ok bool) {
	firstSeq := 0
	hasLast := s.LastRevisionID != ""
	lastSeq := 0

	if s.FirstRevisionID != "" {
		firstSeq, ok = st.revisionSeq(s.FirstRevisionID)
		if !ok {
			return nil, false
		}
	}

	if hasLast {
		lastSeq, ok = st.revisionSeq(s.LastRevisionID)
		if !ok {
			return nil, false
		}
	}

	for i := range st.Revisions {
		r := st.Revisions[i]
		if r.Seq >= firstSeq && (!hasLast || r.Seq <= lastSeq) {
			revs = append(revs, r)
		}
	}

	return revs, true
}

// checkConforms rejects messages that match no accepted revision of the topic's
// schema. Both Avro and Protocol Buffers revisions are checked; definitions
// that cannot be parsed are skipped.
func (m *Mock) checkConforms(project string, s *driver.PubSubSchemaSettings, msgs []driver.PubSubMessage) error {
	if s == nil || s.Schema == "" {
		return nil
	}

	if s.Schema == deletedSchemaName {
		return cerrors.New(cerrors.FailedPrecondition, "the topic's schema has been deleted")
	}

	st, ok := m.schemas.Get(m.schemaKey(project, s.Schema))
	if !ok {
		return nil
	}

	inRange, ok := st.rangeRevisions(s)
	if !ok {
		return cerrors.New(cerrors.FailedPrecondition, "a schema revision the topic is pinned to has been deleted")
	}

	if len(inRange) == 0 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"every revision of %s in the topic's schema revision range has been deleted", s.Schema)
	}

	revisions := parseRevisions(inRange)
	if len(revisions) == 0 {
		return nil
	}

	for i := range msgs {
		if !conforms(revisions, []byte(msgs[i].Data), s.Encoding == encodingBinary) {
			return invalidArg("Request contains an invalid argument: the message does not conform to the schema %s", s.Schema)
		}
	}

	return nil
}

type compiledRevision interface {
	match(data []byte, binary bool) bool
}

type avroRevision struct{ schema *avro.Schema }

func (a avroRevision) match(data []byte, binary bool) bool {
	return matchAvro(a.schema, data, binary)
}

type protoRevision struct {
	desc protoreflect.MessageDescriptor
}

func (p protoRevision) match(data []byte, binary bool) bool {
	msg := dynamicpb.NewMessage(p.desc)
	if binary {
		return proto.Unmarshal(data, msg) == nil
	}

	return protojson.Unmarshal(data, msg) == nil
}

func parseRevisions(revs []schemaRevision) []compiledRevision {
	var out []compiledRevision

	for i := range revs {
		switch revs[i].Type {
		case driver.PubSubSchemaAvro:
			if s, err := avro.Parse(revs[i].Definition); err == nil {
				out = append(out, avroRevision{schema: s})
			}
		case driver.PubSubSchemaProtobuf:
			if desc, err := protoschema.Parse(revs[i].Definition); err == nil {
				out = append(out, protoRevision{desc: desc})
			}
		}
	}

	return out
}

func conforms(revisions []compiledRevision, data []byte, binary bool) bool {
	return slices.ContainsFunc(revisions, func(r compiledRevision) bool {
		return r.match(data, binary)
	})
}

// validEncoding reports whether s is a message encoding. An unspecified one is
// treated as JSON.
func validEncoding(s string) bool {
	switch s {
	case "", encodingUnspecified, encodingJSON, encodingBinary:
		return true
	}

	return false
}

// ValidateSchemaMessage checks a message against a stored or an ad-hoc schema.
func (m *Mock) ValidateSchemaMessage(ctx context.Context, msg *driver.PubSubSchemaMessage) error {
	if !validEncoding(msg.Encoding) {
		return invalidArg("encoding must be JSON or BINARY, got %q", msg.Encoding)
	}

	def, err := m.messageSchemaDef(ctx, msg)
	if err != nil {
		return err
	}

	data, err := decodeBytesField(msg.Message)
	if err != nil {
		return invalidArg("Invalid value at 'message' (TYPE_BYTES), Base64 decoding failed for %q", msg.Message)
	}

	return checkSchemaData(def, data, msg.Encoding == encodingBinary)
}

// messageSchemaDef returns the schema definition a message is validated against.
func (m *Mock) messageSchemaDef(ctx context.Context, msg *driver.PubSubSchemaMessage) (driver.PubSubSchemaDefinition, error) {
	switch {
	case msg.Name != "" && msg.Schema != nil:
		return driver.PubSubSchemaDefinition{}, invalidArg("only one of name and schema may be set")
	case msg.Schema != nil:
		return *msg.Schema, checkDefinition(*msg.Schema)
	case msg.Name == "":
		return driver.PubSubSchemaDefinition{}, invalidArg("one of name and schema must be set")
	}

	id, revID, _ := strings.Cut(msg.Name, "@")
	key := m.schemaKey(m.project(ctx), id)

	st, ok := m.schemas.Get(key)
	if !ok {
		return driver.PubSubSchemaDefinition{}, cerrors.Newf(cerrors.NotFound, "Schema not found: %s", msg.Name)
	}

	i := len(st.Revisions) - 1
	if revID != "" {
		i = st.find(revID)
	}

	if i < 0 {
		return driver.PubSubSchemaDefinition{}, cerrors.Newf(cerrors.NotFound, "Schema not found: %s", msg.Name)
	}

	rev := &st.Revisions[i]

	return driver.PubSubSchemaDefinition{Type: rev.Type, Definition: rev.Definition}, nil
}

func checkSchemaData(def driver.PubSubSchemaDefinition, data []byte, binaryEncoded bool) error {
	const failed = "Invalid data in message: Message failed schema validation."

	if def.Type == driver.PubSubSchemaAvro {
		s, err := avro.Parse(def.Definition)
		if err != nil || !matchAvro(s, data, binaryEncoded) {
			return invalidArg("%s", failed)
		}

		return nil
	}

	desc, err := protoschema.Parse(def.Definition)
	if err != nil {
		return invalidArg("Invalid schema.definition: %v", err)
	}

	msg := dynamicpb.NewMessage(desc)
	if binaryEncoded {
		err = proto.Unmarshal(data, msg)
	} else {
		err = protojson.Unmarshal(data, msg)
	}

	if err != nil {
		return invalidArg("%s %v", failed, err)
	}

	return nil
}

func matchAvro(s *avro.Schema, data []byte, binaryEncoded bool) bool {
	if binaryEncoded {
		return s.MatchBinary(data)
	}

	return s.MatchJSON(data)
}

// decodeBytesField decodes a protobuf JSON bytes field, which may use the
// standard or the URL-safe base64 alphabet, with or without padding.
func decodeBytesField(s string) ([]byte, error) {
	enc := base64.StdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.URLEncoding
	}

	if !strings.HasSuffix(s, "=") {
		enc = enc.WithPadding(base64.NoPadding)
	}

	return enc.DecodeString(s)
}
