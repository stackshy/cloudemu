package servicebus

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestEntityNameValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	putNamespace(t, m, "Standard")

	// A queue and a topic can't share a name in one namespace.
	topicNS := testNS
	topicNS.Name = "topic-names"
	_, _, err := m.PutNamespace(ctx, topicNS, &driver.AzureNamespaceInput{SKU: &driver.AzureNamespaceSKU{Name: "Standard"}})
	require.NoError(t, err)

	_, err = m.PutTopic(ctx, testNS, "valid-topic", &driver.AzureTopicSettings{})
	require.NoError(t, err)
	_, err = m.PutSubscription(ctx, testNS, "valid-topic", "valid-sub", &driver.AzureSubscriptionSettings{})
	require.NoError(t, err)

	subRef := &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "valid-topic", Name: "valid-sub"}

	validQueueTopic := []string{"a", "q1", "orders.v1-a_b", "nested/queue.1_2-3", strings.Repeat("a", maxQueueTopicName)}
	invalidQueueTopic := []string{
		"", "t#x", "bad na*me", "-lead", "trail-", ".lead", "trail.", "_lead", "trail_",
		"/lead", "trail/", "$Default", strings.Repeat("a", maxQueueTopicName+1),
	}

	for _, name := range validQueueTopic {
		_, err := m.PutNamespaceQueue(ctx, testNS, name, &driver.AzureQueueSettings{})
		assert.NoError(t, err, "queue %q should be accepted", name)

		_, err = m.PutTopic(ctx, topicNS, name, &driver.AzureTopicSettings{})
		assert.NoError(t, err, "topic %q should be accepted", name)
	}

	for _, name := range invalidQueueTopic {
		_, err := m.PutNamespaceQueue(ctx, testNS, name, &driver.AzureQueueSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "queue %q: got %v, want InvalidArgument", name, err)

		_, err = m.PutTopic(ctx, topicNS, name, &driver.AzureTopicSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "topic %q: got %v, want InvalidArgument", name, err)

		_, err = m.CreateNamespaceQueue(ctx, testNS, name, &driver.AzureQueueSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "create queue %q: got %v, want InvalidArgument", name, err)

		_, err = m.CreateTopic(ctx, topicNS, name, &driver.AzureTopicSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "create topic %q: got %v, want InvalidArgument", name, err)
	}

	// ARM writes "~" for "/", and the Atom API knows no such name.
	for _, name := range []string{"orders~us~west", "a~b/c"} {
		_, err := m.CreateNamespaceQueue(ctx, testNS, name, &driver.AzureQueueSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "create queue %q: got %v, want InvalidArgument", name, err)

		_, err = m.CreateTopic(ctx, topicNS, name, &driver.AzureTopicSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "create topic %q: got %v, want InvalidArgument", name, err)

		_, err = m.PutNamespaceQueue(ctx, testNS, name, &driver.AzureQueueSettings{})
		assert.NoError(t, err, "queue %q should be accepted", name)

		_, err = m.PutTopic(ctx, topicNS, name, &driver.AzureTopicSettings{})
		assert.NoError(t, err, "topic %q should be accepted", name)
	}

	for _, name := range []string{"~lead", "trail~"} {
		_, err := m.PutNamespaceQueue(ctx, testNS, name, &driver.AzureQueueSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "queue %q: got %v, want InvalidArgument", name, err)
	}

	validSub := []string{"s", "sub.v1-a_b", strings.Repeat("s", maxSubscriptionRuleName)}
	invalidSub := []string{
		"", "t#x", "bad na*me", "a/b", "-lead", "trail-", ".lead", "trail.",
		"_lead", "trail_", "$Default", strings.Repeat("s", maxSubscriptionRuleName+1),
	}

	for _, name := range validSub {
		_, err := m.PutSubscription(ctx, testNS, "valid-topic", name, &driver.AzureSubscriptionSettings{})
		assert.NoError(t, err, "subscription %q should be accepted", name)
	}

	for _, name := range invalidSub {
		_, err := m.PutSubscription(ctx, testNS, "valid-topic", name, &driver.AzureSubscriptionSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "subscription %q: got %v, want InvalidArgument", name, err)

		_, err = m.CreateSubscription(ctx, testNS, "valid-topic", name, &driver.AzureSubscriptionSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "create subscription %q: got %v, want InvalidArgument", name, err)
	}

	validRule := []string{"r", "$Default", "rule.v1-a_b", strings.Repeat("r", maxSubscriptionRuleName)}
	invalidRule := []string{
		"", "t#x", "bad na*me", "a/b", "-lead", "trail-", ".lead", "trail.",
		"_lead", "trail_", "$Other", strings.Repeat("r", maxSubscriptionRuleName+1),
	}

	for _, name := range validRule {
		_, err := m.PutRule(ctx, subRef, name, &driver.AzureRuleSettings{})
		assert.NoError(t, err, "rule %q should be accepted", name)
	}

	for _, name := range invalidRule {
		_, err := m.PutRule(ctx, subRef, name, &driver.AzureRuleSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "rule %q: got %v, want InvalidArgument", name, err)

		_, err = m.CreateRule(ctx, subRef, name, &driver.AzureRuleSettings{})
		assert.True(t, cerrors.IsInvalidArgument(err), "create rule %q: got %v, want InvalidArgument", name, err)
	}
}
