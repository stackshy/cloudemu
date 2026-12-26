package pubsub

import (
	"context"
	"encoding/base64"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	avroString = `{"type":"record","name":"R","fields":[{"name":"a","type":"string"}]}`
	avroInt    = `{"type":"record","name":"R","fields":[{"name":"a","type":"int"}]}`
	protoDef   = `syntax = "proto3"; message M { string a = 1; }`
)

// wantErr asserts the code and the exact message, which the wire returns as is.
func wantErr(t *testing.T, err error, code cerrors.Code, msg string) {
	t.Helper()

	require.Error(t, err)
	assert.Equal(t, code, cerrors.GetCode(err))
	assert.Equal(t, msg, cerrors.Message(err))
}

func TestSchemaRevisions(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	first, err := m.CreateSchema(ctx, "sch", schemaTypeAvro, avroString)
	require.NoError(t, err)

	_, err = m.CreateSchema(ctx, "sch", schemaTypeAvro, avroString)
	wantErr(t, err, cerrors.AlreadyExists, "schema sch already exists")

	_, err = m.DeleteSchemaRevision(ctx, "sch@"+first.RevisionID, "")
	wantErr(t, err, cerrors.FailedPrecondition, "cannot delete the only revision of a schema; delete the schema instead")

	_, err = m.CommitSchema(ctx, "sch", schemaTypeProtobuf, protoDef)
	wantErr(t, err, cerrors.InvalidArgument, "The type of a schema cannot be changed by a commit.")

	_, err = m.CommitSchema(ctx, "none", schemaTypeAvro, avroInt)
	wantErr(t, err, cerrors.NotFound, "schema none not found")

	second, err := m.CommitSchema(ctx, "sch", schemaTypeAvro, avroInt)
	require.NoError(t, err)

	_, err = m.RollbackSchema(ctx, "sch", "")
	wantErr(t, err, cerrors.InvalidArgument,
		"revisionId is required: it must name the revision of schema sch to roll back to")

	_, err = m.RollbackSchema(ctx, "sch", "nope")
	wantErr(t, err, cerrors.NotFound, "schema revision sch@nope not found")

	third, err := m.RollbackSchema(ctx, "sch", first.RevisionID)
	require.NoError(t, err)
	assert.Equal(t, avroString, third.Definition)

	revs, err := m.ListSchemaRevisions(ctx, "sch")
	require.NoError(t, err)
	assert.Equal(t, []driver.GCPSchema{*third, *second, *first}, revs)

	_, err = m.DeleteSchemaRevision(ctx, "sch", "")
	wantErr(t, err, cerrors.InvalidArgument,
		"Invalid schema revision name sch: it must include a revision ID, such as sch@c7cfa2a8")

	// The revision in the name wins over the deprecated parameter.
	gone, err := m.DeleteSchemaRevision(ctx, "sch@"+second.RevisionID, first.RevisionID)
	require.NoError(t, err)
	assert.Equal(t, second, gone)

	_, err = m.GetSchema(ctx, "sch@"+second.RevisionID)
	wantErr(t, err, cerrors.NotFound, "schema sch@"+second.RevisionID+" not found")

	cur, err := m.GetSchema(ctx, "sch")
	require.NoError(t, err)
	assert.Equal(t, third, cur)

	other, err := m.ListSchemas(projectctx.WithProject(ctx, "other"))
	require.NoError(t, err)
	assert.Empty(t, other)

	require.NoError(t, m.DeleteSchema(ctx, "sch"))
	wantErr(t, m.DeleteSchema(ctx, "sch"), cerrors.NotFound, "schema sch not found")
}

func TestValidateSchema(t *testing.T) {
	m, _ := newTestMock()

	require.NoError(t, m.ValidateSchema(schemaTypeAvro, avroString))
	require.NoError(t, m.ValidateSchema(schemaTypeProtobuf, protoDef))

	wantErr(t, m.ValidateSchema(schemaTypeAvro, " "), cerrors.InvalidArgument, "Schema definition must not be empty.")
	wantErr(t, m.ValidateSchema(schemaTypeAvro, `"nope"`), cerrors.InvalidArgument, "Invalid Avro schema: invalid Avro schema")
	wantErr(t, m.ValidateSchema(schemaTypeProtobuf, "enum E {}"), cerrors.InvalidArgument,
		"Invalid protocol buffer schema: no message definition found.")
	wantErr(t, m.ValidateSchema("XML", "x"), cerrors.InvalidArgument, "Schema type must be one of AVRO or PROTOCOL_BUFFER.")
}

func TestTopicSchemaRange(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	first, err := m.CreateSchema(ctx, "sch", schemaTypeAvro, avroString)
	require.NoError(t, err)
	second, err := m.CommitSchema(ctx, "sch", schemaTypeAvro, avroInt)
	require.NoError(t, err)

	const ref = "projects/test-project/schemas/sch"

	ref1 := driver.GCPSchemaSettings{Schema: ref, FirstRevisionID: first.RevisionID, LastRevisionID: first.RevisionID}
	require.NoError(t, m.CheckSchemaSettings(ctx, ref1))

	for _, tc := range []struct {
		s    driver.GCPSchemaSettings
		code cerrors.Code
		msg  string
	}{
		{driver.GCPSchemaSettings{Schema: ref, Encoding: "XML"}, cerrors.InvalidArgument,
			"schemaSettings.encoding must be JSON or BINARY"},
		{driver.GCPSchemaSettings{Schema: "none"}, cerrors.NotFound, "Schema not found: none"},
		{driver.GCPSchemaSettings{Schema: ref, FirstRevisionID: "nope"}, cerrors.NotFound,
			"Schema revision not found for " + ref},
		{driver.GCPSchemaSettings{Schema: ref, FirstRevisionID: second.RevisionID, LastRevisionID: first.RevisionID},
			cerrors.InvalidArgument, "schemaSettings.firstRevisionId must not be newer than lastRevisionId"},
	} {
		wantErr(t, m.CheckSchemaSettings(ctx, tc.s), tc.code, tc.msg)
	}

	revs, err := m.TopicSchemas(ctx, ref1)
	require.NoError(t, err)
	assert.Equal(t, []driver.GCPSchema{*first}, revs)
	require.NoError(t, m.CheckTopicMessages(ref1, revs, [][]byte{[]byte(`{"a":"x"}`)}))
	wantErr(t, m.CheckTopicMessages(ref1, revs, [][]byte{[]byte(`{"a":1}`)}), cerrors.InvalidArgument,
		"Request contains an invalid argument: the message does not conform to the schema "+ref)

	_, err = m.DeleteSchemaRevision(ctx, "sch@"+first.RevisionID, "")
	require.NoError(t, err)

	_, err = m.TopicSchemas(ctx, ref1)
	wantErr(t, err, cerrors.FailedPrecondition,
		"every revision of "+ref+" in the topic's schema revision range has been deleted")
	wantErr(t, m.CheckSchemaSettings(ctx, ref1), cerrors.NotFound, "Schema revision not found for "+ref)

	_, err = m.TopicSchemas(ctx, driver.GCPSchemaSettings{Schema: driver.GCPDeletedSchema})
	wantErr(t, err, cerrors.FailedPrecondition, "the topic's schema has been deleted")
}

func TestValidateSchemaMessage(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateSchema(ctx, "sch", schemaTypeAvro, avroString)
	require.NoError(t, err)

	good := base64.StdEncoding.EncodeToString([]byte(`{"a":"x"}`))
	adHoc := &driver.GCPSchema{Type: schemaTypeProtobuf, Definition: protoDef}

	require.NoError(t, m.ValidateSchemaMessage(ctx, &driver.GCPSchemaMessage{Name: "sch", Message: good}))
	require.NoError(t, m.ValidateSchemaMessage(ctx, &driver.GCPSchemaMessage{Schema: adHoc, Message: good}))

	for msg, req := range map[string]driver.GCPSchemaMessage{
		`encoding must be JSON or BINARY, got "XML"`:                              {Name: "sch", Encoding: "XML"},
		"only one of name and schema may be set":                                  {Name: "sch", Schema: adHoc},
		"one of name and schema must be set":                                      {Message: "!"},
		"Schema type must be one of AVRO or PROTOCOL_BUFFER.":                     {Schema: &driver.GCPSchema{Definition: "x"}},
		"Invalid data in message: Message failed schema validation.":              {Name: "sch", Message: "e30="},
		`Invalid value at 'message' (TYPE_BYTES), Base64 decoding failed for "!"`: {Name: "sch", Message: "!"},
	} {
		wantErr(t, m.ValidateSchemaMessage(ctx, &req), cerrors.InvalidArgument, msg)
	}

	wantErr(t, m.ValidateSchemaMessage(ctx, &driver.GCPSchemaMessage{Name: "none"}), cerrors.NotFound,
		"Schema not found: none")
}
