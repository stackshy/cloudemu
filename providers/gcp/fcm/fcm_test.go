package fcm

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(
		config.WithClock(fc),
		config.WithRegion("us-central1"),
		config.WithProjectID("test-project"),
	)

	return New(opts)
}

func createTestTopic(t *testing.T, m *Mock, name string) *driver.TopicInfo {
	t.Helper()

	info, err := m.CreateTopic(context.Background(), driver.TopicConfig{Name: name})
	require.NoError(t, err)

	return info
}

func TestCreateTopic(t *testing.T) {
	tests := []struct {
		name      string
		cfg       driver.TopicConfig
		setup     func(*Mock)
		expectErr bool
	}{
		{
			name: "basic topic",
			cfg:  driver.TopicConfig{Name: "my-topic"},
		},
		{
			name: "with display name",
			cfg:  driver.TopicConfig{Name: "alerts", DisplayName: "Alert Notifications"},
		},
		{
			name: "with tags",
			cfg: driver.TopicConfig{
				Name: "tagged-topic",
				Tags: map[string]string{"env": "prod", "team": "platform"},
			},
		},
		{
			name:      "empty name",
			cfg:       driver.TopicConfig{},
			expectErr: true,
		},
		{
			name:      "illegal characters",
			cfg:       driver.TopicConfig{Name: "bad topic!"},
			expectErr: true,
		},
		{
			name: "duplicate topic",
			cfg:  driver.TopicConfig{Name: "dup"},
			setup: func(m *Mock) {
				_, _ = m.CreateTopic(context.Background(), driver.TopicConfig{Name: "dup"})
			},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			if tc.setup != nil {
				tc.setup(m)
			}

			info, err := m.CreateTopic(context.Background(), tc.cfg)
			if tc.expectErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			assert.NotEmpty(t, info.ID)
			assert.NotEmpty(t, info.ResourceID)
			assert.Equal(t, tc.cfg.Name, info.Name)
			assert.Equal(t, tc.cfg.DisplayName, info.DisplayName)
			assert.Equal(t, 0, info.SubscriptionCount)
		})
	}
}

func TestCreateTopicWithTags(t *testing.T) {
	m := newTestMock()
	tags := map[string]string{"env": "staging", "service": "notifications"}

	info, err := m.CreateTopic(context.Background(), driver.TopicConfig{
		Name: "tagged",
		Tags: tags,
	})
	require.NoError(t, err)

	assert.Equal(t, "staging", info.Tags["env"])
	assert.Equal(t, "notifications", info.Tags["service"])

	// Verify tags are copied and not shared.
	tags["env"] = "production"
	assert.Equal(t, "staging", info.Tags["env"])
}

func TestDeleteTopic(t *testing.T) {
	tests := []struct {
		name      string
		topicID   string
		setup     func(*Mock) string
		expectErr bool
	}{
		{
			name: "success",
			setup: func(m *Mock) string {
				info, _ := m.CreateTopic(context.Background(), driver.TopicConfig{Name: "del"})
				return info.Name
			},
		},
		{
			name:      "not found",
			topicID:   "nonexistent-topic",
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			id := tc.topicID

			if tc.setup != nil {
				id = tc.setup(m)
			}

			err := m.DeleteTopic(context.Background(), id)
			if tc.expectErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
		})
	}
}

func TestDeleteTopicRemovesFromList(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	info := createTestTopic(t, m, "to-delete")

	err := m.DeleteTopic(ctx, info.Name)
	require.NoError(t, err)

	topics, err := m.ListTopics(ctx, scope.Scope{})
	require.NoError(t, err)
	assert.Equal(t, 0, len(topics))
}

func TestGetTopic(t *testing.T) {
	tests := []struct {
		name      string
		topicID   string
		setup     func(*Mock) string
		expectErr bool
	}{
		{
			name: "success",
			setup: func(m *Mock) string {
				info, _ := m.CreateTopic(context.Background(), driver.TopicConfig{
					Name:        "get-me",
					DisplayName: "Get Me",
				})
				return info.Name
			},
		},
		{
			name:      "not found",
			topicID:   "nonexistent-topic",
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			id := tc.topicID

			if tc.setup != nil {
				id = tc.setup(m)
			}

			info, err := m.GetTopic(context.Background(), id)
			if tc.expectErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			assert.Equal(t, "get-me", info.Name)
			assert.Equal(t, "Get Me", info.DisplayName)
		})
	}
}

func TestGetTopicSubscriptionCount(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	topic := createTestTopic(t, m, "sub-count")

	info, err := m.GetTopic(ctx, topic.Name)
	require.NoError(t, err)
	assert.Equal(t, 0, info.SubscriptionCount)

	_, err = m.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID:  topic.Name,
		Protocol: "email",
		Endpoint: "a@b.com",
	})
	require.NoError(t, err)

	_, err = m.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID:  topic.Name,
		Protocol: "sms",
		Endpoint: "+1234567890",
	})
	require.NoError(t, err)

	info, err = m.GetTopic(ctx, topic.Name)
	require.NoError(t, err)
	assert.Equal(t, 2, info.SubscriptionCount)
}

func TestListTopics(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	topics, err := m.ListTopics(ctx, scope.Scope{})
	require.NoError(t, err)
	assert.Equal(t, 0, len(topics))

	createTestTopic(t, m, "topic-1")
	createTestTopic(t, m, "topic-2")
	createTestTopic(t, m, "topic-3")

	topics, err = m.ListTopics(ctx, scope.Scope{})
	require.NoError(t, err)
	assert.Equal(t, 3, len(topics))
}

func TestSubscribe(t *testing.T) {
	tests := []struct {
		name      string
		cfg       driver.SubscriptionConfig
		setup     func(*Mock) driver.SubscriptionConfig
		expectErr bool
	}{
		{
			name: "email subscription",
			setup: func(m *Mock) driver.SubscriptionConfig {
				info := createTopicHelper(m, "sub-topic")
				return driver.SubscriptionConfig{
					TopicID: info.Name, Protocol: "email", Endpoint: "user@example.com",
				}
			},
		},
		{
			name: "sms subscription",
			setup: func(m *Mock) driver.SubscriptionConfig {
				info := createTopicHelper(m, "sms-topic")
				return driver.SubscriptionConfig{
					TopicID: info.Name, Protocol: "sms", Endpoint: "+1234567890",
				}
			},
		},
		{
			name: "nonexistent topic",
			cfg: driver.SubscriptionConfig{
				TopicID: "nonexistent-topic", Protocol: "email", Endpoint: "a@b.com",
			},
			expectErr: true,
		},
		{
			name: "empty protocol",
			setup: func(m *Mock) driver.SubscriptionConfig {
				info := createTopicHelper(m, "no-proto")
				return driver.SubscriptionConfig{
					TopicID: info.Name, Protocol: "", Endpoint: "a@b.com",
				}
			},
			expectErr: true,
		},
		{
			name: "empty endpoint",
			setup: func(m *Mock) driver.SubscriptionConfig {
				info := createTopicHelper(m, "no-endpoint")
				return driver.SubscriptionConfig{
					TopicID: info.Name, Protocol: "email", Endpoint: "",
				}
			},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			cfg := tc.cfg

			if tc.setup != nil {
				cfg = tc.setup(m)
			}

			sub, err := m.Subscribe(context.Background(), cfg)
			if tc.expectErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			assert.NotEmpty(t, sub.ID)
			assert.Equal(t, cfg.Protocol, sub.Protocol)
			assert.Equal(t, cfg.Endpoint, sub.Endpoint)
			assert.Equal(t, "confirmed", sub.Status)
		})
	}
}

func createTopicHelper(m *Mock, name string) *driver.TopicInfo {
	info, _ := m.CreateTopic(context.Background(), driver.TopicConfig{Name: name})
	return info
}

func TestMultipleSubscriptionsSameTopic(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	topic := createTestTopic(t, m, "multi-sub")

	_, err := m.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "email", Endpoint: "a@b.com",
	})
	require.NoError(t, err)

	_, err = m.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "sms", Endpoint: "+111",
	})
	require.NoError(t, err)

	_, err = m.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "https", Endpoint: "https://hook.example.com",
	})
	require.NoError(t, err)

	subs, err := m.ListSubscriptions(ctx, topic.Name)
	require.NoError(t, err)
	assert.Equal(t, 3, len(subs))
}

func TestUnsubscribe(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	topic := createTestTopic(t, m, "unsub-topic")

	sub, err := m.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "email", Endpoint: "a@b.com",
	})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		err := m.Unsubscribe(ctx, sub.ID)
		require.NoError(t, err)

		subs, err := m.ListSubscriptions(ctx, topic.Name)
		require.NoError(t, err)
		assert.Equal(t, 0, len(subs))
	})

	t.Run("not found", func(t *testing.T) {
		err := m.Unsubscribe(ctx, "nonexistent-sub-id")
		require.Error(t, err)
	})
}

func TestListSubscriptions(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	topic := createTestTopic(t, m, "list-subs")

	subs, err := m.ListSubscriptions(ctx, topic.Name)
	require.NoError(t, err)
	assert.Equal(t, 0, len(subs))

	_, err = m.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "email", Endpoint: "x@y.com",
	})
	require.NoError(t, err)

	subs, err = m.ListSubscriptions(ctx, topic.Name)
	require.NoError(t, err)
	assert.Equal(t, 1, len(subs))
}

func TestListSubscriptionsNonexistentTopic(t *testing.T) {
	m := newTestMock()

	_, err := m.ListSubscriptions(context.Background(), "nonexistent-topic")
	require.Error(t, err)
}

func TestPublish(t *testing.T) {
	tests := []struct {
		name      string
		input     driver.PublishInput
		setup     func(*Mock) driver.PublishInput
		expectErr bool
	}{
		{
			name: "success",
			setup: func(m *Mock) driver.PublishInput {
				info := createTopicHelper(m, "pub-topic")
				return driver.PublishInput{
					TopicID: info.Name,
					Message: "hello world",
					Subject: "greetings",
				}
			},
		},
		{
			name: "with attributes",
			setup: func(m *Mock) driver.PublishInput {
				info := createTopicHelper(m, "attr-topic")
				return driver.PublishInput{
					TopicID:    info.Name,
					Message:    "test",
					Attributes: map[string]string{"key": "value"},
				}
			},
		},
		{
			name: "nonexistent topic",
			input: driver.PublishInput{
				TopicID: "nonexistent-topic",
				Message: "hello",
			},
			expectErr: true,
		},
		{
			name: "empty message",
			setup: func(m *Mock) driver.PublishInput {
				info := createTopicHelper(m, "empty-msg")
				return driver.PublishInput{TopicID: info.Name, Message: ""}
			},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			input := tc.input

			if tc.setup != nil {
				input = tc.setup(m)
			}

			out, err := m.Publish(context.Background(), input)
			if tc.expectErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			assert.NotEmpty(t, out.MessageID)
		})
	}
}

func TestPortablePublishAttributes(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	topic := createTestTopic(t, m, "orders")
	attrs := map[string]string{"from": "billing"}

	_, err := m.Publish(ctx, driver.PublishInput{TopicID: topic.Name, Message: "paid", Attributes: attrs})
	require.NoError(t, err)

	for _, msg := range []driver.GCPMessage{
		{Topic: "news", Data: attrs},
		{Topic: "news", Data: attrs, ValidateOnly: true},
		{Topic: "news", AndroidData: attrs},
		{Topic: "news", AndroidData: attrs, ValidateOnly: true},
	} {
		_, err = m.SendMessage(ctx, msg)
		require.True(t, errors.IsInvalidArgument(err), "reserved key: %v", err)
		assert.False(t, m.topics.Has("news"))
	}

	td, ok := m.topics.Get(topic.Name)
	require.True(t, ok)
	require.Len(t, td.messages, 1)
	assert.Equal(t, attrs, td.messages[0].Attributes)
}

func TestPublishReturnsUniqueMessageIDs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	topic := createTestTopic(t, m, "unique-ids")

	out1, err := m.Publish(ctx, driver.PublishInput{TopicID: topic.Name, Message: "msg1"})
	require.NoError(t, err)

	out2, err := m.Publish(ctx, driver.PublishInput{TopicID: topic.Name, Message: "msg2"})
	require.NoError(t, err)

	assert.NotEqual(t, out1.MessageID, out2.MessageID)
}

// TestSendMessageValidateOnly: the typed Go library sends to an FCM target the same
// way messages:send does, creating the topic on first use.
func TestSendMessageValidateOnly(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	out, err := m.SendMessage(ctx, driver.GCPMessage{Topic: "news", ValidateOnly: true})
	require.NoError(t, err)
	assert.Equal(t, driver.GCPDryRunMessageID, out.MessageID)

	_, err = m.GetTopic(ctx, "news")
	require.True(t, errors.IsNotFound(err), "a dry run creates no topic")

	out, err = m.SendMessage(ctx, driver.GCPMessage{Topic: "news"})
	require.NoError(t, err)
	assert.NotEqual(t, driver.GCPDryRunMessageID, out.MessageID)

	_, err = m.GetTopic(ctx, "news")
	require.NoError(t, err)

	_, err = m.SendMessage(ctx, driver.GCPMessage{FID: "f", Token: "t"})
	require.True(t, errors.IsInvalidArgument(err), "two targets: %v", err)
}

// TestConcurrentFirstSends: sends racing to create one topic all keep their message.
func TestConcurrentFirstSends(t *testing.T) {
	const sends = 50

	m := newTestMock()

	var wg sync.WaitGroup

	for range sends {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, err := m.SendMessage(context.Background(), driver.GCPMessage{Topic: "news"})
			assert.NoError(t, err)
		}()
	}

	wg.Wait()

	td, ok := m.topics.Get("news")
	require.True(t, ok)
	assert.Len(t, td.messages, sends)
}

func TestCheckMessageTarget(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CheckMessageTarget(t.Context(), "", "topic", ""))
	require.ErrorContains(t, m.CheckMessageTarget(t.Context(), "", "", ""), "is required")
	require.ErrorContains(t, m.CheckMessageTarget(t.Context(), "token", "topic", ""), "may be set")
	require.ErrorContains(t, m.CheckMessageTarget(t.Context(), "", "orders topic", ""), "message.topic")
	require.ErrorContains(t, m.CheckMessageTarget(t.Context(), "", "", "bad"), "message.condition")
}

func TestSendMessage(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	for _, tc := range []struct {
		msg         driver.GCPMessage
		topic, text string
	}{
		{driver.GCPMessage{Topic: "news", Title: "t", Body: "hello"}, "news", "hello"},
		{driver.GCPMessage{Topic: "news", Data: map[string]string{"k": "v"}}, "news", "data"},
		{driver.GCPMessage{FID: "installation"}, directTopic, "message"},
		{driver.GCPMessage{Token: "device"}, directTopic, "message"},
		{driver.GCPMessage{Condition: "'a' in topics"}, directTopic, "message"},
	} {
		out, err := m.SendMessage(ctx, tc.msg)
		require.NoError(t, err)

		td, ok := m.topics.Get(tc.topic)
		require.True(t, ok)

		last := td.messages[len(td.messages)-1]
		assert.Equal(t, out.MessageID, last.ID)
		assert.Equal(t, tc.text, last.Message)
		assert.Equal(t, tc.msg.Title, last.Subject)
	}

	_, err := m.SendMessage(ctx, driver.GCPMessage{Token: "device", Topic: "other"})
	require.ErrorContains(t, err, "may be set")
	assert.False(t, m.topics.Has("other"))
}
