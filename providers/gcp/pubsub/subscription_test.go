package pubsub

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const testProject = "test-project"

func addTopic(t *testing.T, m *Mock, names ...string) {
	t.Helper()

	for _, name := range names {
		_, err := m.CreateTopic(context.Background(), name, &driver.PubSubTopicSettings{})
		require.NoError(t, err)
	}
}

func addSub(t *testing.T, m *Mock, name string, s driver.PubSubSubscriptionSettings) *driver.PubSubSubscription {
	t.Helper()

	sub, err := m.CreateSubscription(context.Background(), name, &s)
	require.NoError(t, err)

	return sub
}

func TestSubscriptionLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	addTopic(t, m, "orders")

	sub := addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders", Labels: map[string]string{"env": "dev"}})
	assert.Equal(t, testProject, sub.Project)
	assert.Equal(t, "projects/test-project/topics/orders", sub.Settings.Topic)
	assert.Equal(t, 10, sub.Settings.AckDeadlineSeconds)
	assert.Equal(t, "604800s", sub.Settings.MessageRetentionDuration)
	assert.Equal(t, "2678400s", sub.Settings.ExpirationPolicy.TTL)
	assert.Equal(t, "ACTIVE", sub.State)

	sub.Settings.Labels["env"] = "changed"

	got, err := m.GetSubscription(ctx, "worker")
	require.NoError(t, err)
	assert.Equal(t, "dev", got.Settings.Labels["env"], "a returned subscription is a copy")

	_, err = m.CreateSubscription(ctx, "worker", &driver.PubSubSubscriptionSettings{Topic: "orders"})
	assert.True(t, cerrors.IsAlreadyExists(err), "second create: %v", err)

	got, err = m.UpdateSubscription(ctx, "worker",
		&driver.PubSubSubscriptionSettings{AckDeadlineSeconds: 30, Labels: map[string]string{"env": "prod"}},
		[]string{driver.PubSubSubscriptionAckDeadline})
	require.NoError(t, err)
	assert.Equal(t, 30, got.Settings.AckDeadlineSeconds)
	assert.Equal(t, "dev", got.Settings.Labels["env"], "a field outside the mask stays")

	require.NoError(t, m.ModifyPushConfig(ctx, "worker", json.RawMessage(`{"pushEndpoint":"http://127.0.0.1/x"}`)))
	assert.Len(t, m.PushTargets(testProject, "orders", 0), 1)

	other, err := m.ListSubscriptions(scope.WithProject(ctx, "other"))
	require.NoError(t, err)
	assert.Empty(t, other)

	attached, err := m.ListTopicSubscriptions(ctx, "orders")
	require.NoError(t, err)
	assert.Len(t, attached, 1)

	require.NoError(t, m.DeleteTopic(ctx, "orders"))

	got, err = m.GetSubscription(ctx, "worker")
	require.NoError(t, err)
	assert.Equal(t, "_deleted-topic_", got.Settings.Topic)

	require.NoError(t, m.DeleteSubscription(ctx, "worker"))

	_, err = m.GetSubscription(ctx, "worker")
	assert.True(t, cerrors.IsNotFound(err), "read after delete: %v", err)
}

func TestSubscriptionRejects(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})

	push := json.RawMessage(`{"pushEndpoint":"http://127.0.0.1/x"}`)

	for name, tc := range map[string]struct {
		settings driver.PubSubSubscriptionSettings
		code     cerrors.Code
	}{
		"no topic":      {driver.PubSubSubscriptionSettings{}, cerrors.InvalidArgument},
		"missing topic": {driver.PubSubSubscriptionSettings{Topic: "nope"}, cerrors.NotFound},
		"ack deadline":  {driver.PubSubSubscriptionSettings{Topic: "orders", AckDeadlineSeconds: 5}, cerrors.InvalidArgument},
		"filter":        {driver.PubSubSubscriptionSettings{Topic: "orders", Filter: "attributes."}, cerrors.InvalidArgument},
		"two configs": {
			driver.PubSubSubscriptionSettings{Topic: "orders", PushConfig: push, BigQueryConfig: json.RawMessage(`{"table":"p.d.t"}`)},
			cerrors.InvalidArgument,
		},
		"missing dead letter topic": {
			driver.PubSubSubscriptionSettings{Topic: "orders", DeadLetterPolicy: &driver.PubSubDeadLetterPolicy{DeadLetterTopic: "nope"}},
			cerrors.NotFound,
		},
		"dead letter attempts": {
			driver.PubSubSubscriptionSettings{
				Topic: "orders", DeadLetterPolicy: &driver.PubSubDeadLetterPolicy{DeadLetterTopic: "orders", MaxDeliveryAttempts: 4},
			},
			cerrors.InvalidArgument,
		},
		"backoff": {
			driver.PubSubSubscriptionSettings{
				Topic: "orders", RetryPolicy: &driver.PubSubRetryPolicy{MinimumBackoff: "60s", MaximumBackoff: "30s"},
			},
			cerrors.InvalidArgument,
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateSubscription(ctx, "bad", &tc.settings)
			assert.Equal(t, tc.code, cerrors.GetCode(err), "%v", err)
		})
	}

	for name, tc := range map[string]struct {
		fields   []string
		settings driver.PubSubSubscriptionSettings
	}{
		"empty mask":         {nil, driver.PubSubSubscriptionSettings{}},
		"immutable":          {[]string{"filter"}, driver.PubSubSubscriptionSettings{Filter: `attributes.a = "1"`}},
		"dotted known field": {[]string{"pushConfig.pushEndpoint"}, driver.PubSubSubscriptionSettings{}},
		"dotted unknown":     {[]string{"pushConfig.noSuch"}, driver.PubSubSubscriptionSettings{}},
		"dotted retry":       {[]string{"retryPolicy.minimumBackoff"}, driver.PubSubSubscriptionSettings{}},
		"dotted expiration":  {[]string{"expirationPolicy.ttl"}, driver.PubSubSubscriptionSettings{}},
	} {
		_, err := m.UpdateSubscription(ctx, "worker", &tc.settings, tc.fields)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}

	_, err := m.CreateSubscription(ctx, "bad-surrogate", &driver.PubSubSubscriptionSettings{
		Topic: "orders", Filter: `attributes.a = "\uD800"`,
	})
	assert.True(t, cerrors.IsInvalidArgument(err), "surrogate escape \\uD800: %v", err)

	_, err = m.CreateSubscription(ctx, "bad-long-surrogate", &driver.PubSubSubscriptionSettings{
		Topic: "orders", Filter: `attributes.a = "\U0000D800"`,
	})
	assert.True(t, cerrors.IsInvalidArgument(err), "surrogate escape \\U0000D800: %v", err)

	_, err = m.Pull(ctx, "orders", 1)
	assert.True(t, cerrors.IsNotFound(err), "pull missing subscription with topic name: %v", err)

	_, err = m.ListTopicSubscriptions(ctx, "missing")
	assert.True(t, cerrors.IsNotFound(err), "list subscriptions of missing topic: %v", err)

	require.NoError(t, m.DetachSubscription(ctx, "worker"))
	listed, err := m.ListTopicSubscriptions(ctx, "orders")
	require.NoError(t, err)
	assert.Empty(t, listed, "detached subscription must not be listed on topic")
}

func TestSubscriptionIAMPolicyEtag(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})

	first, err := m.GetSubscriptionIAMPolicy(ctx, "worker")
	require.NoError(t, err)

	policy := &driver.PubSubIAMPolicy{
		Etag: first.Etag, Bindings: []driver.PubSubIAMBinding{{Role: "roles/pubsub.subscriber", Members: []string{"user:a@example.com"}}},
	}

	set, err := m.SetSubscriptionIAMPolicy(ctx, "worker", policy)
	require.NoError(t, err)
	assert.NotEqual(t, first.Etag, set.Etag)

	_, err = m.SetSubscriptionIAMPolicy(ctx, "worker", policy)
	assert.Error(t, err, "the etag is stale")
}

// TestSubscriptionNameIsFixed updates a subscription through a mask that names
// its name.
func TestSubscriptionNameIsFixed(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})

	for _, same := range []string{"", "projects/test-project/subscriptions/worker"} {
		_, err := m.UpdateSubscription(ctx, "worker", &driver.PubSubSubscriptionSettings{Name: same}, []string{"name"})
		require.NoError(t, err, "name %q", same)
	}

	_, err := m.UpdateSubscription(ctx, "worker",
		&driver.PubSubSubscriptionSettings{Name: "projects/test-project/subscriptions/other"}, []string{"name"})
	assert.True(t, cerrors.IsInvalidArgument(err), "rename: %v", err)
}
