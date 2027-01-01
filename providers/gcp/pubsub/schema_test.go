package pubsub

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func avroDef(text string) driver.PubSubSchemaDefinition {
	return driver.PubSubSchemaDefinition{Type: driver.PubSubSchemaAvro, Definition: text}
}

// TestPubSubSchemaSnapshot restores schemas, topics and their messages into a
// new mock: reads are the same, a pinned topic still checks what it takes, and
// message and revision ids go on without repeating.
func TestPubSubSchemaSnapshot(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	first, err := src.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)
	second, err := src.CommitSchema(ctx, "order", avroDef(`"string"`))
	require.NoError(t, err)

	_, err = src.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{
		Labels: map[string]string{"env": "prod"}, MessageRetentionDuration: "600s", KMSKeyName: "key",
		SchemaSettings:       &driver.PubSubSchemaSettings{Schema: "order", Encoding: "JSON", LastRevisionID: first.RevisionID},
		MessageStoragePolicy: []byte(`{"allowedPersistenceRegions":["us-east1"]}`),
	})
	require.NoError(t, err)

	_, err = src.SetTopicIAMPolicy(ctx, "orders", &driver.PubSubIAMPolicy{
		Bindings: []driver.PubSubIAMBinding{{Role: "roles/pubsub.viewer", Members: []string{"allUsers"}, Condition: []byte(`{"title":"t"}`)}},
	})
	require.NoError(t, err)

	added, err := src.PublishMessages(ctx, "orders", []driver.PubSubMessage{{Data: "1"}, {Data: "2", Attributes: map[string]string{"a": "b"}}})
	require.NoError(t, err)
	src.TrimTopicLog("", "orders", 1)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	_, err = dst.CreateSchema(ctx, "replaced", avroDef(`"int"`))
	require.NoError(t, err)
	require.NoError(t, dst.Restore(ctx, seg))

	for name, read := range map[string]func(m *Mock) (any, error){
		"schemas":   func(m *Mock) (any, error) { return m.ListSchemas(ctx) },
		"revisions": func(m *Mock) (any, error) { return m.ListSchemaRevisions(ctx, "order") },
		"topics":    func(m *Mock) (any, error) { return m.ListTopics(ctx) },
		"policy":    func(m *Mock) (any, error) { return m.GetTopicIAMPolicy(ctx, "orders") },
		"log":       func(m *Mock) (any, error) { return m.TopicLog("", "orders"), nil },
	} {
		want, err := read(src)
		require.NoError(t, err, name)

		got, err := read(dst)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}

	_, err = dst.PublishMessages(ctx, "orders", []driver.PubSubMessage{{Data: `"text"`}})
	assert.True(t, cerrors.IsInvalidArgument(err), "the topic is pinned to the first revision: %v", err)

	more, err := dst.PublishMessages(ctx, "orders", []driver.PubSubMessage{{Data: "3"}})
	require.NoError(t, err)
	assert.Equal(t, 2, more.Base)
	assert.NotContains(t, []string{added.Messages[0].ID, added.Messages[1].ID}, more.Messages[0].ID)

	third, err := dst.CommitSchema(ctx, "order", avroDef(`"long"`))
	require.NoError(t, err)
	assert.NotContains(t, []string{first.RevisionID, second.RevisionID}, third.RevisionID)
}

func TestSchemaRevisions(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	first, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)
	assert.Equal(t, &driver.PubSubSchema{
		Project: "test-project", Name: "order", Type: "AVRO", Definition: `"int"`,
		RevisionID: first.RevisionID, RevisionCreateTime: clk.Now(),
	}, first)

	clk.Advance(time.Minute)

	second, err := m.CommitSchema(ctx, "order", avroDef(`"string"`))
	require.NoError(t, err)

	third, err := m.RollbackSchema(ctx, "order", first.RevisionID)
	require.NoError(t, err)
	assert.Equal(t, first.Definition, third.Definition)
	assert.NotEqual(t, first.RevisionID, third.RevisionID)

	got, err := m.GetSchema(ctx, "order@"+second.RevisionID)
	require.NoError(t, err)
	assert.Equal(t, second, got)

	got, err = m.DeleteSchemaRevision(ctx, "order", third.RevisionID)
	require.NoError(t, err)
	assert.Equal(t, second, got, "the current revision")

	deleteCtx, deleted := driver.WithDeletedSchemaRevision(ctx)
	got, err = m.DeleteSchemaRevision(deleteCtx, "order@"+first.RevisionID, "")
	require.NoError(t, err)
	assert.Equal(t, second, got, "the current revision")
	assert.Equal(t, first, deleted, "the deleted revision")

	_, err = m.DeleteSchemaRevision(ctx, "order", second.RevisionID)
	assert.True(t, cerrors.IsFailedPrecondition(err), "%v", err)

	revs, err := m.ListSchemaRevisions(ctx, "order")
	require.NoError(t, err)
	assert.Equal(t, []driver.PubSubSchema{*second}, revs)

	// Another project has its own schemas.
	other := scope.WithProject(ctx, "other")
	list, err := m.ListSchemas(other)
	require.NoError(t, err)
	assert.Empty(t, list)

	for name, call := range map[string]func() error{
		"get":      func() error { _, err := m.GetSchema(other, "order"); return err },
		"get old":  func() error { _, err := m.GetSchema(ctx, "order@"+first.RevisionID); return err },
		"commit":   func() error { _, err := m.CommitSchema(other, "order", avroDef(`"int"`)); return err },
		"list":     func() error { _, err := m.ListSchemaRevisions(other, "order"); return err },
		"rollback": func() error { _, err := m.RollbackSchema(ctx, "order", first.RevisionID); return err },
		"delete":   func() error { return m.DeleteSchema(other, "order") },
	} {
		assert.True(t, cerrors.IsNotFound(call()), name)
	}
}

func TestSchemaRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	for _, def := range []driver.PubSubSchemaDefinition{
		{Type: "AVRO"}, {Type: "AVRO", Definition: "{"}, {Type: "PROTOCOL_BUFFER", Definition: "syntax"},
		{Type: "PROTOCOL_BUFFER", Definition: `syntax = "proto3"; message M { Missing a = 1; }`},
		{Definition: `"int"`},
	} {
		assert.True(t, cerrors.IsInvalidArgument(m.ValidateSchema(ctx, def)), "%+v", def)

		_, err := m.CreateSchema(ctx, "order", def)
		assert.True(t, cerrors.IsInvalidArgument(err), "%+v", def)
	}

	_, err := m.CreateSchema(ctx, "goog-order", avroDef(`"int"`))
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	proto := driver.PubSubSchemaDefinition{Type: driver.PubSubSchemaProtobuf, Definition: "message A {}"}
	_, err = m.CreateSchema(ctx, "order", proto)
	require.NoError(t, err)
	_, err = m.CreateSchema(ctx, "order", proto)
	assert.True(t, cerrors.IsAlreadyExists(err), "%v", err)
	_, err = m.CommitSchema(ctx, "order", avroDef(`"int"`))
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	// Over the 300 KiB limit only with its padding, which is stored too.
	padded := driver.PubSubSchemaDefinition{Type: proto.Type, Definition: proto.Definition + strings.Repeat(" ", 300<<10)}
	_, err = m.CreateSchema(ctx, "padded", padded)
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
	_, err = m.CommitSchema(ctx, "order", padded)
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
}

func TestSchemaIAMPolicyEtagAndRollback(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)

	_, err = m.RollbackSchema(ctx, "order", "")
	assert.True(t, cerrors.IsInvalidArgument(err), "rollback without revisionId: %v", err)

	_, err = m.DeleteSchemaRevision(ctx, "order", "")
	assert.True(t, cerrors.IsInvalidArgument(err), "delete revision without id: %v", err)

	pol, err := m.GetSchemaIAMPolicy(ctx, "order")
	require.NoError(t, err)
	assert.Equal(t, 1, pol.Version)
	assert.NotEmpty(t, pol.Etag)

	next := &driver.PubSubIAMPolicy{
		Etag:     pol.Etag,
		Bindings: []driver.PubSubIAMBinding{{Role: "roles/pubsub.viewer", Members: []string{"user:a@example.com"}}},
	}

	set, err := m.SetSchemaIAMPolicy(ctx, "order", next)
	require.NoError(t, err)
	assert.NotEqual(t, pol.Etag, set.Etag)

	_, err = m.SetSchemaIAMPolicy(ctx, "order", next)
	assert.Error(t, err, "stale etag must be rejected")

	_, err = m.GetSchemaIAMPolicy(ctx, "missing")
	assert.True(t, cerrors.IsNotFound(err))
}

func TestPublishValidatesProtobufSchema(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	def := driver.PubSubSchemaDefinition{
		Type:       driver.PubSubSchemaProtobuf,
		Definition: `syntax = "proto3"; message Order { string id = 1; int32 qty = 2; }`,
	}
	_, err := m.CreateSchema(ctx, "order", def)
	require.NoError(t, err)

	_, err = m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{
		SchemaSettings: &driver.PubSubSchemaSettings{Schema: "projects/test-project/schemas/order", Encoding: encodingJSON},
	})
	require.NoError(t, err)

	_, err = m.PublishMessages(ctx, "orders", []driver.PubSubMessage{{Data: `{"id":"x","qty":2}`}})
	require.NoError(t, err)

	_, err = m.PublishMessages(ctx, "orders", []driver.PubSubMessage{{Data: `not json`}})
	assert.True(t, cerrors.IsInvalidArgument(err), "invalid protobuf JSON must fail: %v", err)

	// An unparseable protobuf revision already stored is skipped on publish.
	m.schemas.Set(scope.Key(testProject, "legacy"), &schemaState{
		Counter: 1,
		Revisions: []schemaRevision{{
			ID: "00000001", Seq: 1, Type: driver.PubSubSchemaProtobuf, Definition: "syntax = \"proto3\"; message M { Missing x = 1; }",
		}},
	})
	_, err = m.CreateTopic(ctx, "legacy-topic", &driver.PubSubTopicSettings{
		SchemaSettings: &driver.PubSubSchemaSettings{Schema: "projects/test-project/schemas/legacy", Encoding: encodingJSON},
	})
	require.NoError(t, err)

	_, err = m.PublishMessages(ctx, "legacy-topic", []driver.PubSubMessage{{Data: `anything`}})
	require.NoError(t, err)
}

// TestDeleteSchemaOnTopic checks a topic whose schema is deleted says so and
// takes no messages, even when a schema of that name comes back.
func TestDeleteSchemaOnTopic(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)

	for name, ref := range map[string]string{"short": "order", "full": "projects/test-project/schemas/order", "none": ""} {
		_, err = m.CreateTopic(ctx, name, &driver.PubSubTopicSettings{
			SchemaSettings: &driver.PubSubSchemaSettings{Schema: ref, Encoding: "BINARY"},
		})
		require.NoError(t, err)
	}

	require.NoError(t, m.DeleteSchema(ctx, "order"))
	_, err = m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)

	for name, deleted := range map[string]bool{"short": true, "full": true, "none": false} {
		topic, err := m.GetTopic(ctx, name)
		require.NoError(t, err)
		assert.Equal(t, deleted, topic.Settings.SchemaSettings.Schema == "_deleted-schema_", name)
		assert.Equal(t, "BINARY", topic.Settings.SchemaSettings.Encoding)

		_, err = m.PublishMessages(ctx, name, []driver.PubSubMessage{{Data: "\x02"}})
		assert.Equal(t, deleted, cerrors.IsFailedPrecondition(err), "%s: %v", name, err)
	}
}

// TestTopicSchemaRange checks that deleting a bound of a topic's revision range
// narrows the range, and that an emptied range refuses publishes.
func TestTopicSchemaRange(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	first, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)
	second, err := m.CommitSchema(ctx, "order", avroDef(`"string"`))
	require.NoError(t, err)
	third, err := m.CommitSchema(ctx, "order", avroDef(`"boolean"`))
	require.NoError(t, err)

	_, err = m.CreateTopic(ctx, "ranged", &driver.PubSubTopicSettings{SchemaSettings: &driver.PubSubSchemaSettings{
		Schema: "order", Encoding: encodingJSON,
		FirstRevisionID: first.RevisionID, LastRevisionID: second.RevisionID,
	}})
	require.NoError(t, err)

	publish := func(data string) error {
		_, err := m.PublishMessages(ctx, "ranged", []driver.PubSubMessage{{Data: data}})
		return err
	}

	require.NoError(t, publish(`1`))

	_, err = m.DeleteSchemaRevision(ctx, "order@"+first.RevisionID, "")
	require.NoError(t, err)
	require.NoError(t, publish(`"x"`))
	assert.True(t, cerrors.IsInvalidArgument(publish(`1`)))
	assert.True(t, cerrors.IsInvalidArgument(publish(`true`)), "%s is past the range", third.RevisionID)

	_, err = m.DeleteSchemaRevision(ctx, "order@"+second.RevisionID, "")
	require.NoError(t, err)
	assert.True(t, cerrors.IsFailedPrecondition(publish(`"x"`)))
}

func TestValidateSchemaMessage(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)

	good := base64.StdEncoding.EncodeToString([]byte(`1`))
	adHoc := &driver.PubSubSchemaDefinition{
		Type: driver.PubSubSchemaProtobuf, Definition: `syntax = "proto3"; message M { string a = 1; }`,
	}

	require.NoError(t, m.ValidateSchemaMessage(ctx, &driver.PubSubSchemaMessage{Name: "order", Message: good}))
	require.NoError(t, m.ValidateSchemaMessage(ctx, &driver.PubSubSchemaMessage{
		Schema: adHoc, Message: base64.StdEncoding.EncodeToString([]byte(`{"a":"x"}`)),
	}))

	for name, msg := range map[string]driver.PubSubSchemaMessage{
		"bad encoding":    {Name: "order", Encoding: "XML"},
		"name and schema": {Name: "order", Schema: adHoc},
		"neither":         {Message: good},
		"bad ad-hoc type": {Schema: &driver.PubSubSchemaDefinition{Definition: "x"}},
		"no match":        {Name: "order", Message: "e30="},
		"bad base64":      {Name: "order", Message: "!"},
	} {
		err = m.ValidateSchemaMessage(ctx, &msg)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}

	err = m.ValidateSchemaMessage(ctx, &driver.PubSubSchemaMessage{Name: "none"})
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
}
