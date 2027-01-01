package servicebus

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestTopicSettings(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	putNamespace(t, m, "Standard")
	putTopicTree(t, m)

	topics, err := m.ListTopics(ctx, testNS)
	require.NoError(t, err)
	require.Len(t, topics, 1)
	assert.Equal(t, 2, topics[0].SubscriptionCount)
	assert.Equal(t, driver.AzureTopicSettings{
		Status: "Active", MaxMessageSizeInKilobytes: 256, MaxSizeInMegabytes: 1024, DefaultMessageTimeToLive: maxTimeToLive,
		AutoDeleteOnIdle: maxTimeToLive, DuplicateDetectionHistoryTimeWindow: "PT10M", EnableBatchedOperations: ptrOf(true),
	}, topics[0].Settings)

	_, err = m.PutTopic(ctx, testNS, "events", &driver.AzureTopicSettings{RequiresDuplicateDetection: true})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	subs, err := m.ListSubscriptions(ctx, testNS, "events")
	require.NoError(t, err)
	require.Len(t, subs, 2)
	assert.Equal(t, driver.AzureSubscriptionSettings{
		Status: "Active", MaxDeliveryCount: 10, LockDuration: "PT1M", DefaultMessageTimeToLive: maxTimeToLive,
		AutoDeleteOnIdle: maxTimeToLive, DeadLetteringOnFilterError: ptrOf(true), EnableBatchedOperations: ptrOf(true),
	}, subs[0].Settings)

	_, err = m.PutSubscription(ctx, testNS, "events", "all", &driver.AzureSubscriptionSettings{RequiresSession: true})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	basic, _ := newTestMock()
	putNamespace(t, basic, "Basic")
	_, err = basic.PutTopic(ctx, testNS, "events", &driver.AzureTopicSettings{})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
}

// TestPublishToTopicFilters checks which subscriptions a message reaches, by
// SQL and correlation filter over system and application properties.
func TestPublishToTopicFilters(t *testing.T) {
	ctx := context.Background()

	for _, tt := range []struct {
		name string
		rule driver.AzureRuleSettings
		msg  driver.SendMessageInput
		want bool
	}{
		{"default rule", driver.AzureRuleSettings{}, driver.SendMessageInput{}, true},
		{"sql on a quoted property", driver.AzureRuleSettings{SQLFilter: &driver.AzureSQLExpression{Expression: "region = 'eu'"}},
			driver.SendMessageInput{Attributes: map[string]string{"Region": `"eu"`}}, true},
		{"sql no match", driver.AzureRuleSettings{SQLFilter: &driver.AzureSQLExpression{Expression: "region = 'eu'"}},
			driver.SendMessageInput{Attributes: map[string]string{"region": "us"}}, false},
		{"correlation", driver.AzureRuleSettings{CorrelationFilter: &driver.AzureCorrelationFilter{
			CorrelationID: "c1", Properties: map[string]string{"region": "eu"},
		}}, driver.SendMessageInput{
			SystemProperties: map[string]string{"CorrelationId": "c1"}, Attributes: map[string]string{"region": "eu"},
		}, true},
		{"correlation property differs", driver.AzureRuleSettings{CorrelationFilter: &driver.AzureCorrelationFilter{
			Properties: map[string]string{"region": "eu"},
		}}, driver.SendMessageInput{}, false},
		{"correlation id differs", driver.AzureRuleSettings{CorrelationFilter: &driver.AzureCorrelationFilter{CorrelationID: "c1"}},
			driver.SendMessageInput{SystemProperties: map[string]string{"CorrelationId": "c2"}}, false},
		{"correlation without a filter", driver.AzureRuleSettings{FilterType: "CorrelationFilter"}, driver.SendMessageInput{}, true},
	} {
		m, _ := newTestMock()
		putNamespace(t, m, "Standard")
		sub := putTopicTree(t, m)

		_, err := m.PutRule(ctx, sub, "only-eu", &tt.rule)
		require.NoError(t, err, tt.name)

		msg := tt.msg
		msg.Body = "m"
		require.NoError(t, m.PublishToTopic(ctx, "", "events", &msg), tt.name)

		ep, ok := m.ResolveSubscription("", "events", "eu")
		require.True(t, ok)
		assert.Equal(t, tt.want, len(receiveBodies(t, m, ep.URL)) == 1, tt.name)
	}
}

// TestPublishToTopicTTL checks a message lives for the shortest of its own, the
// topic's and the subscription's time to live.
func TestPublishToTopicTTL(t *testing.T) {
	ctx := context.Background()

	for _, tt := range []struct {
		topic, sub string
		msg        int
		want       time.Duration
	}{
		{"PT10M", "PT5M", 0, 5 * time.Minute},
		{"PT5M", "", 0, 5 * time.Minute},
		{"PT10M", "PT5M", 60, time.Minute},
		{"", "", 0, 0},
	} {
		m, clk := newTestMock()
		putNamespace(t, m, "Standard")
		_, err := m.PutTopic(ctx, testNS, "t", &driver.AzureTopicSettings{DefaultMessageTimeToLive: tt.topic})
		require.NoError(t, err)
		s, err := m.PutSubscription(ctx, testNS, "t", "s", &driver.AzureSubscriptionSettings{DefaultMessageTimeToLive: tt.sub})
		require.NoError(t, err)

		in := &driver.SendMessageInput{Body: "m"}
		if tt.msg > 0 {
			in.MessageTTLSeconds = &tt.msg
		}

		require.NoError(t, m.PublishToTopic(ctx, testNS.Name, "t", in))

		msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: s.URL, MaxMessages: 1})
		require.NoError(t, err)
		require.Len(t, msgs, 1)

		if tt.want == 0 {
			assert.True(t, msgs[0].ExpiresAt.IsZero(), "%+v", tt)
		} else {
			assert.Equal(t, clk.Now().Add(tt.want), msgs[0].ExpiresAt, "%+v", tt)
		}
	}
}

func TestRuleSettings(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	putNamespace(t, m, "Standard")
	putTopicTree(t, m)

	sub := &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "events", Name: "all"}

	rule, err := m.GetRule(ctx, sub, "$Default")
	require.NoError(t, err)

	want := driver.AzureRuleSettings{
		Action: &driver.AzureSQLExpression{}, FilterType: "SqlFilter",
		SQLFilter: &driver.AzureSQLExpression{Expression: "1=1", CompatibilityLevel: 20},
	}
	assert.Equal(t, want, rule.Settings)

	rule.Settings.SQLFilter.Expression = "changed"
	rule, err = m.GetRule(ctx, sub, "$Default")
	require.NoError(t, err)
	assert.Equal(t, want, rule.Settings, "a returned rule is a copy")

	long := make([]byte, maxSQLExpression+1)
	_, err = m.PutRule(ctx, sub, "r", &driver.AzureRuleSettings{Action: &driver.AzureSQLExpression{Expression: string(long)}})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	_, err = m.GetRule(ctx, sub, "r")
	assert.Equal(t, "rule not found: r", cerrors.Message(err))

	existed, err := m.DeleteRule(ctx, sub, "r")
	require.NoError(t, err)
	assert.False(t, existed)
}
