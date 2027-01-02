package pubsub

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestTopicLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	in := &driver.PubSubTopicSettings{Labels: map[string]string{"env": "dev"}, KMSKeyName: "k1", SatisfiesPZS: true}
	topic, err := m.CreateTopic(ctx, "orders", in)
	require.NoError(t, err)
	assert.Equal(t, &driver.PubSubTopic{Project: "test-project", Name: "orders", Settings: *in}, topic)

	// Input and output are copies.
	in.Labels["env"], topic.Settings.Labels["env"] = "x", "y"

	topic, err = m.UpdateTopic(ctx, "orders", &driver.PubSubTopicSettings{
		Labels: map[string]string{"env": "prod"}, MessageRetentionDuration: "700s", KMSKeyName: "ignored",
	}, []string{"labels", "messageRetentionDuration"})
	require.NoError(t, err)
	assert.Equal(t, driver.PubSubTopicSettings{
		Labels: map[string]string{"env": "prod"}, MessageRetentionDuration: "700s", KMSKeyName: "k1", SatisfiesPZS: true,
	}, topic.Settings)

	_, err = m.UpdateTopic(ctx, "orders", &driver.PubSubTopicSettings{}, []string{"unknown"})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	// The topic and the queue of that name are one resource.
	queues, err := m.ListQueues(ctx, "")
	require.NoError(t, err)
	require.Len(t, queues, 1)
	assert.Equal(t, map[string]string{"env": "prod"}, queues[0].Tags)

	_, err = m.CreateQueue(ctx, driver.QueueConfig{Name: "queue"})
	require.NoError(t, err)
	_, err = m.CreateTopic(scope.WithProject(ctx, "other"), "orders", &driver.PubSubTopicSettings{})
	require.NoError(t, err)

	topics, err := m.ListTopics(ctx)
	require.NoError(t, err)
	assert.Len(t, topics, 2)

	topics, err = m.ListTopics(scope.AllProjects(ctx))
	require.NoError(t, err)
	assert.Len(t, topics, 3)

	_, err = m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{})
	assert.True(t, cerrors.IsAlreadyExists(err), "%v", err)

	require.NoError(t, m.DeleteTopic(ctx, "orders"))

	for name, call := range map[string]func() error{
		"get":     func() error { _, err := m.GetTopic(ctx, "orders"); return err },
		"update":  func() error { _, err := m.UpdateTopic(ctx, "orders", in, []string{"labels"}); return err },
		"delete":  func() error { return m.DeleteTopic(ctx, "orders") },
		"publish": func() error { _, err := m.PublishMessages(ctx, "orders", nil); return err },
		"policy":  func() error { _, err := m.GetTopicIAMPolicy(ctx, "orders"); return err },
		"set policy": func() error {
			_, err := m.SetTopicIAMPolicy(ctx, "orders", &driver.PubSubIAMPolicy{})
			return err
		},
	} {
		assert.True(t, cerrors.IsNotFound(call()), name)
	}

	// A new topic of the same name starts with its own settings.
	topic, err = m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{})
	require.NoError(t, err)
	assert.Empty(t, topic.Settings.KMSKeyName)
}

func TestTopicRejectsBadSettings(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	first, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)
	second, err := m.CommitSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)

	invalid, missing := cerrors.InvalidArgument, cerrors.NotFound

	for name, tt := range map[string]struct {
		settings driver.PubSubTopicSettings
		want     cerrors.Code
	}{
		"label":     {driver.PubSubTopicSettings{Labels: map[string]string{"A": ""}}, invalid},
		"retention": {driver.PubSubTopicSettings{MessageRetentionDuration: "5s"}, invalid},
		"encoding": {driver.PubSubTopicSettings{
			SchemaSettings: &driver.PubSubSchemaSettings{Schema: "order", Encoding: "XML"},
		}, invalid},
		"schema":   {driver.PubSubTopicSettings{SchemaSettings: &driver.PubSubSchemaSettings{Schema: "none"}}, missing},
		"revision": {driver.PubSubTopicSettings{SchemaSettings: &driver.PubSubSchemaSettings{Schema: "order", FirstRevisionID: "x"}}, missing},
		"revision order": {driver.PubSubTopicSettings{SchemaSettings: &driver.PubSubSchemaSettings{
			Schema: "order", FirstRevisionID: second.RevisionID, LastRevisionID: first.RevisionID,
		}}, invalid},
	} {
		_, err := m.CreateTopic(ctx, "orders", &tt.settings)
		assert.Equal(t, tt.want, cerrors.GetCode(err), "%s: %v", name, err)
	}

	_, err = m.CreateTopic(ctx, "1orders", &driver.PubSubTopicSettings{})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	_, err = m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{})
	require.NoError(t, err)

	_, err = m.UpdateTopic(ctx, "orders", &driver.PubSubTopicSettings{}, nil)
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
	_, err = m.UpdateTopic(ctx, "orders", &driver.PubSubTopicSettings{MessageRetentionDuration: "5s"}, []string{"messageRetentionDuration"})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	// Only the named fields are checked.
	_, err = m.UpdateTopic(ctx, "orders", &driver.PubSubTopicSettings{MessageRetentionDuration: "5s"}, []string{"labels"})
	assert.NoError(t, err)
}

func TestTopicIAMPolicyEtag(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{})
	require.NoError(t, err)

	unset, err := m.GetTopicIAMPolicy(ctx, "orders")
	require.NoError(t, err)
	assert.Equal(t, 1, unset.Version)

	policy := &driver.PubSubIAMPolicy{
		Etag: unset.Etag, Bindings: []driver.PubSubIAMBinding{{Role: "roles/viewer", Members: []string{"allUsers"}}},
	}
	set, err := m.SetTopicIAMPolicy(ctx, "orders", policy)
	require.NoError(t, err)
	assert.NotEqual(t, unset.Etag, set.Etag)

	_, err = m.SetTopicIAMPolicy(ctx, "orders", policy)
	assert.Equal(t, driver.PubSubEtagMismatch, cerrors.ReasonOf(err), "%v", err)
	assert.Equal(t, cerrors.Aborted, cerrors.GetCode(err))

	policy.Bindings[0].Members[0], set.Bindings[0].Members[0] = "x", "y"

	got, err := m.GetTopicIAMPolicy(ctx, "orders")
	require.NoError(t, err)
	assert.Equal(t, []string{"allUsers"}, got.Bindings[0].Members)
}

// TestTopicLogIndexes checks an index names the same message after a trim and
// after the topic is deleted and made again.
func TestTopicLogIndexes(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	assert.Zero(t, m.TopicLog("", "orders"))
	m.TrimTopicLog("", "orders", 5)

	_, err := m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{MessageRetentionDuration: "600s"})
	require.NoError(t, err)

	attrs := map[string]string{"k": "v"}

	for i := range 6 {
		added := m.AppendMessages("", "orders", []driver.PubSubMessage{{Data: fmt.Sprint(i), Attributes: attrs}})
		assert.Equal(t, i, added.Base)
		assert.Equal(t, clk.Now(), added.Messages[0].PublishTime)
	}

	attrs["k"] = "changed"
	before := m.TopicLog("test-project", "orders")

	for _, to := range []int{1, 1, 4} {
		m.TrimTopicLog("", "orders", to)
	}

	require.NoError(t, m.DeleteTopic(ctx, "orders"))
	_, err = m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{})
	require.NoError(t, err)

	log := m.TopicLog("", "orders")
	assert.Equal(t, 4, log.Base)
	assert.Equal(t, before.Messages[4:], log.Messages)
	assert.Equal(t, "v", log.Messages[0].Attributes["k"])
	assert.Equal(t, "0", before.Messages[0].Data, "an earlier read is not changed by a trim")
	assert.Equal(t, "600s", before.Retention)
	assert.Empty(t, log.Retention)

	m.TrimTopicLog("", "orders", 100)
	assert.Equal(t, 6, m.AppendMessages("", "orders", []driver.PubSubMessage{{Data: "6"}}).Base)
}

// TestConcurrentTopicUse runs publishers, trimmers, updates, schema commits and
// snapshots together: no message or revision is lost, and -race sees no shared
// value change under a reader.
func TestConcurrentTopicUse(t *testing.T) {
	const workers, each = 4, 25

	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)
	_, err = m.CreateTopic(ctx, "orders", &driver.PubSubTopicSettings{SchemaSettings: &driver.PubSubSchemaSettings{Schema: "order"}})
	require.NoError(t, err)

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			for i := range each {
				_, err := m.PublishMessages(ctx, "orders", []driver.PubSubMessage{{Data: fmt.Sprint(i)}})
				assert.NoError(t, err)
			}
		})
		wg.Go(func() {
			for i := range each {
				for _, msg := range m.TopicLog("", "orders").Messages {
					assert.NotEmpty(t, msg.ID)
				}

				m.TrimTopicLog("", "orders", i)
			}
		})
		wg.Go(func() {
			_, err := m.CommitSchema(ctx, "order", avroDef(`"int"`))
			assert.NoError(t, err)
			_, err = m.UpdateTopic(ctx, "orders", &driver.PubSubTopicSettings{Labels: map[string]string{"a": "b"}}, []string{"labels"})
			assert.NoError(t, err)
			_, err = m.ListQueues(ctx, "")
			assert.NoError(t, err)
			_, err = snapshottest.Take(ctx, m, snapshot.Options{})
			assert.NoError(t, err)
		})
	}

	wg.Wait()

	log := m.TopicLog("", "orders")
	assert.Equal(t, workers*each, log.Base+len(log.Messages))

	revs, err := m.ListSchemaRevisions(ctx, "order")
	require.NoError(t, err)
	assert.Len(t, revs, workers+1)
}

func TestParseUpdateMask(t *testing.T) {
	got, err := parseUpdateMask("Subscription", []string{"ack_deadline_seconds", " labels ", ""})
	require.NoError(t, err)
	assert.Equal(t, []string{"ackDeadlineSeconds", "labels"}, got)

	for _, fields := range [][]string{nil, {""}, {"nope"}, {"pushConfig.pushEndpoint"}} {
		_, err = parseUpdateMask("Subscription", fields)
		assert.True(t, cerrors.IsInvalidArgument(err), "%q: %v", fields, err)
	}
}
