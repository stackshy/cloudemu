package servicebus

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TestEntityNamesIgnoreCase checks that queue, topic, subscription and rule
// names are matched without case, as Azure does, and keep the casing they were
// created with.
func TestEntityNamesIgnoreCase(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	putNamespace(t, m, "Standard")

	_, err := m.PutNamespaceQueue(ctx, testNS, "Orders", &driver.AzureQueueSettings{})
	require.NoError(t, err)

	q, err := m.GetNamespaceQueue(ctx, testNS, "ORDERS")
	require.NoError(t, err)
	assert.Equal(t, "Orders", q.Name)

	q, err = m.PutNamespaceQueue(ctx, testNS, "orders", &driver.AzureQueueSettings{MaxDeliveryCount: 3})
	require.NoError(t, err)
	assert.Equal(t, "Orders", q.Name)

	queues, err := m.ListNamespaceQueues(ctx, testNS)
	require.NoError(t, err)
	require.Len(t, queues, 1, "a put in another casing must update the queue, not add one")
	assert.Equal(t, int32(3), queues[0].Settings.MaxDeliveryCount)

	_, err = m.PutTopic(ctx, testNS, "ORDERS", &driver.AzureTopicSettings{})
	assert.True(t, cerrors.IsAlreadyExists(err), "a topic may not take a queue's name in another casing: %v", err)

	_, err = m.PutTopic(ctx, testNS, "Events", &driver.AzureTopicSettings{})
	require.NoError(t, err)

	topic, err := m.GetTopic(ctx, testNS, "events")
	require.NoError(t, err)
	assert.Equal(t, "Events", topic.Name)

	_, err = m.PutSubscription(ctx, testNS, "EVENTS", "All", &driver.AzureSubscriptionSettings{})
	require.NoError(t, err)

	sub, err := m.GetSubscription(ctx, testNS, "events", "ALL")
	require.NoError(t, err)
	assert.Equal(t, "All", sub.Name)
	assert.Equal(t, "Events", sub.Topic, "the topic as it was created")

	ref := &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "eVeNtS", Name: "all"}
	_, err = m.PutRule(ctx, ref, "OnlyEU", &driver.AzureRuleSettings{SQLFilter: &driver.AzureSQLExpression{Expression: "1=1"}})
	require.NoError(t, err)

	rule, err := m.GetRule(ctx, ref, "onlyeu")
	require.NoError(t, err)
	assert.Equal(t, "OnlyEU", rule.Name)
	assert.Equal(t, "Events", rule.Topic, "the topic as it was created")
	assert.Equal(t, "All", rule.Subscription, "the subscription as it was created")

	rule, err = m.PutRule(ctx, ref, "ONLYEU", &driver.AzureRuleSettings{SQLFilter: &driver.AzureSQLExpression{Expression: "2=2"}})
	require.NoError(t, err)
	assert.Equal(t, "OnlyEU", rule.Name)

	rules, err := m.ListRules(ctx, ref)
	require.NoError(t, err)
	assert.Len(t, rules, 2, "$Default and OnlyEU")

	authScope := &driver.AzureAuthorizationScope{Namespace: testNS, Queue: "ORDERS"}
	authRule, err := m.PutAuthorizationRule(ctx, authScope, "send", []string{"Send"})
	require.NoError(t, err)
	assert.Equal(t, "Orders", authRule.Queue, "the queue as it was created")

	existed, err := m.DeleteRule(ctx, ref, "onlyEU")
	require.NoError(t, err)
	assert.True(t, existed)

	existed, err = m.DeleteSubscription(ctx, testNS, "EVENTS", "aLL")
	require.NoError(t, err)
	assert.True(t, existed)

	existed, err = m.DeleteTopic(ctx, testNS, "EVENTS")
	require.NoError(t, err)
	assert.True(t, existed)

	existed, err = m.DeleteNamespaceQueue(ctx, testNS, "oRdErS")
	require.NoError(t, err)
	assert.True(t, existed)

	queues, err = m.ListNamespaceQueues(ctx, testNS)
	require.NoError(t, err)
	assert.Empty(t, queues)
}

// TestDataPlaneNamesIgnoreCase checks that a data-plane address finds its
// entity in any casing, also after the state is saved and restored.
func TestDataPlaneNamesIgnoreCase(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	putNamespace(t, src, "Standard")
	putTopicTree(t, src)

	_, err := src.PutNamespaceQueue(ctx, testNS, "Orders", &driver.AzureQueueSettings{})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	for name, m := range map[string]*Mock{"live": src, "restored": dst} {
		q, ok := m.ResolveQueue(testNS.Name, "ORDERS")
		require.True(t, ok, "%s: queue", name)

		_, ok = m.ResolveTopic(testNS.Name, "Events")
		assert.True(t, ok, "%s: topic", name)

		s, ok := m.ResolveSubscription(testNS.Name, "EVENTS", "All")
		assert.True(t, ok, "%s: subscription", name)

		_, err = m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "hi"})
		require.NoError(t, err, name)

		require.NoError(t, m.PublishToTopic(ctx, testNS.Name, "EVENTS", &driver.SendMessageInput{Body: "hi"}), name)

		msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: s.URL, MaxMessages: 10})
		require.NoError(t, err, name)
		assert.Len(t, msgs, 1, "%s: the subscription found in another casing gets the message", name)
	}
}

// TestEntityKeyPrefersExactMatch covers state saved before names were compared
// without case, which can hold two keys that differ only in case.
func TestEntityKeyPrefersExactMatch(t *testing.T) {
	m := map[string]int{"orders": 1, "Orders": 2}

	assert.Equal(t, "orders", entityKey(m, "orders"))
	assert.Equal(t, "Orders", entityKey(m, "Orders"))
	assert.Equal(t, "Orders", entityKey(m, "ORDERS"), "another casing finds the smallest key")
	assert.Equal(t, "missing", entityKey(m, "missing"))
}
