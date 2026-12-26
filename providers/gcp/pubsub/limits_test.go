package pubsub

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TestPublishLimits publishes through the driver, so a library user meets the
// limits an SDK client meets.
func TestPublishLimits(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	addTopic(t, m, "orders")

	attrs := func(n int) map[string]string {
		out := make(map[string]string, n)
		for i := range n {
			out[fmt.Sprintf("k%d", i)] = "v"
		}

		return out
	}

	many := make([]driver.PubSubMessage, maxPublishCount+1)
	for i := range many {
		many[i] = body("a")
	}

	one := func(msg driver.PubSubMessage) []driver.PubSubMessage { return []driver.PubSubMessage{msg} }

	for _, tt := range []struct {
		name string
		msgs []driver.PubSubMessage
		want string
	}{
		{"one message", one(body("a")), ""},
		{"attributes only", one(driver.PubSubMessage{Attributes: attrs(maxAttributes)}), ""},
		{"most messages", many[:maxPublishCount], ""},
		{"most bytes", one(body(strings.Repeat("a", maxPublishBytes))), ""},
		{"no message", nil, "message_count is too small"},
		{"too many messages", many, "You passed 1001 in the request, but the maximum value is 1000."},
		{"too many bytes", one(body(strings.Repeat("a", maxPublishBytes+1))), "Request payload size exceeds the limit: 10485760 bytes."},
		{"empty message", one(driver.PubSubMessage{OrderingKey: "k"}), "One or more messages is empty"},
		{"too many attributes", one(driver.PubSubMessage{Attributes: attrs(maxAttributes + 1)}), "at most 100 attributes"},
		{"empty key", one(driver.PubSubMessage{Attributes: map[string]string{"": "v"}}), "between 1 and 256 bytes"},
		{"reserved key", one(driver.PubSubMessage{Attributes: map[string]string{"googx": "v"}}), "must not start with 'goog': googx"},
		{
			"long value", one(driver.PubSubMessage{Attributes: map[string]string{"k": strings.Repeat("v", maxAttrValueBytes+1)}}),
			"Attribute values must be at most 1024 bytes.",
		},
		{
			"long ordering key", one(driver.PubSubMessage{Data: "a", OrderingKey: strings.Repeat("k", maxOrderingKeySize+1)}),
			"The ordering key must be at most 1024 bytes.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := m.TopicLog(testProject, "orders")

			added, err := m.PublishMessages(ctx, "orders", tt.msgs)
			if tt.want == "" {
				require.NoError(t, err)
				assert.Len(t, added.Messages, len(tt.msgs))

				return
			}

			assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
			require.ErrorContains(t, err, tt.want)
			assert.Len(t, m.TopicLog(testProject, "orders").Messages, len(before.Messages), "nothing is published")
		})
	}
}

func TestCheckID(t *testing.T) {
	for id, want := range map[string]bool{
		"abc": true, "Orders-1_a.b~c+d%e": true, strings.Repeat("a", 255): true,
		"ab": false, strings.Repeat("a", 256): false, "1abc": false, "a b c": false, "Google-topic": false,
	} {
		assert.Equal(t, want, checkID("topic", id) == nil, id)
	}
}

func TestCheckRetention(t *testing.T) {
	for in, want := range map[string]bool{
		"": true, "600s": true, "2678400s": true, "600.5s": true,
		"599s": false, "2678401s": false, "10m": false, "-1s": false, "s": false, "1e300s": false,
	} {
		assert.Equal(t, want, checkRetention(in) == nil, in)
	}

	d, ok := parseDuration("1.5s")
	assert.True(t, ok)
	assert.Equal(t, 1500*time.Millisecond, d)
}

func TestCheckLabels(t *testing.T) {
	many := map[string]string{}
	for i := range maxLabels + 1 {
		many[fmt.Sprintf("k%d", i)] = "v"
	}

	for _, tt := range []struct {
		name   string
		labels map[string]string
		want   bool
	}{
		{"none", nil, true},
		{"letters, digits, - and _", map[string]string{"a-1_b": "x-1_y", "é": ""}, true},
		{"empty key", map[string]string{"": "v"}, false},
		{"digit first", map[string]string{"1a": "v"}, false},
		{"upper case key", map[string]string{"aB": "v"}, false},
		{"upper case value", map[string]string{"a": "V"}, false},
		{"long value", map[string]string{"a": strings.Repeat("v", maxLabelRune+1)}, false},
		{"too many", many, false},
	} {
		assert.Equal(t, tt.want, checkLabels(tt.labels) == nil, tt.name)
	}
}
