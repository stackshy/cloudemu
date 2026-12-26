package pubsub

import (
	"context"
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
	assert.Equal(t, second, got)

	_, err = m.DeleteSchemaRevision(ctx, "order", first.RevisionID)
	require.NoError(t, err)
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
		{Type: "AVRO"}, {Type: "AVRO", Definition: "{"}, {Type: "PROTOCOL_BUFFER", Definition: "syntax"}, {Definition: `"int"`},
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

// TestValidateMessage checks messages against stored schemas, at a revision or
// the current one, and against definitions sent along.
func TestValidateMessage(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	first, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)
	_, err = m.CommitSchema(ctx, "order", avroDef(`"string"`))
	require.NoError(t, err)

	proto := driver.PubSubSchemaDefinition{Type: driver.PubSubSchemaProtobuf, Definition: "message A {}"}
	_, err = m.CreateSchema(ctx, "proto", proto)
	require.NoError(t, err)

	const full = "projects/test-project/schemas/order"

	for name, tc := range map[string]struct {
		in   driver.PubSubMessageValidation
		want func(error) bool // nil when the message is valid
	}{
		"current revision":  {in: driver.PubSubMessageValidation{Schema: full, Message: []byte(`"a"`), Encoding: "JSON"}},
		"does not conform":  {driver.PubSubMessageValidation{Schema: full, Message: []byte(`1`), Encoding: "JSON"}, cerrors.IsInvalidArgument},
		"earlier revision":  {in: driver.PubSubMessageValidation{Schema: full + "@" + first.RevisionID, Message: []byte(`1`), Encoding: "JSON"}},
		"short name":        {in: driver.PubSubMessageValidation{Schema: "order", Message: []byte(`"a"`), Encoding: "JSON"}},
		"definition":        {in: driver.PubSubMessageValidation{Definition: avroDef(`"int"`), Message: []byte("\x02"), Encoding: "BINARY"}},
		"binary as JSON":    {driver.PubSubMessageValidation{Definition: avroDef(`"int"`), Message: []byte("\x02"), Encoding: "JSON"}, cerrors.IsInvalidArgument},
		"stored protobuf":   {in: driver.PubSubMessageValidation{Schema: "proto", Message: []byte("x"), Encoding: "BINARY"}},
		"bad definition":    {driver.PubSubMessageValidation{Definition: avroDef("{"), Message: []byte("1"), Encoding: "JSON"}, cerrors.IsInvalidArgument},
		"no schema":         {driver.PubSubMessageValidation{Message: []byte("1"), Encoding: "JSON"}, cerrors.IsInvalidArgument},
		"no encoding":       {driver.PubSubMessageValidation{Schema: "order", Message: []byte(`"a"`)}, cerrors.IsInvalidArgument},
		"missing schema":    {driver.PubSubMessageValidation{Schema: "gone", Message: []byte("1"), Encoding: "JSON"}, cerrors.IsNotFound},
		"missing revision":  {driver.PubSubMessageValidation{Schema: "order@00000000", Message: []byte("1"), Encoding: "JSON"}, cerrors.IsNotFound},
		"another project's": {driver.PubSubMessageValidation{Schema: "projects/other/schemas/order", Message: []byte("1"), Encoding: "JSON"}, cerrors.IsNotFound},
	} {
		err := m.ValidateMessage(ctx, tc.in)
		if tc.want == nil {
			assert.NoError(t, err, name)
		} else {
			assert.True(t, tc.want(err), "%s: %v", name, err)
		}
	}
}
