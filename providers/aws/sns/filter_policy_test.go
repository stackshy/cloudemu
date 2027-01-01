package sns_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	snsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sns"
	sqsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sqs"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// snsToSQS wires an SNS topic to an SQS queue, applies the given subscription
// attributes, publishes one message, and returns the delivered bodies.
func snsToSQS(t *testing.T, subAttrs map[string]string, msg string, attrs map[string]string) []string {
	t.Helper()

	ctx := context.Background()
	opts := config.NewOptions()

	sqs := sqsprovider.New(opts)
	sns := snsprovider.New(opts)
	sns.SetSQSDeliverer(sqs)

	q, err := sqs.CreateQueue(ctx, mqdriver.QueueConfig{Name: "inbox"})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	topic, err := sns.CreateTopic(ctx, sndriver.TopicConfig{Name: "feed"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	sub, err := sns.Subscribe(ctx, sndriver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "sqs", Endpoint: q.ARN,
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	for k, v := range subAttrs {
		if err := sns.SetSubscriptionAttribute(ctx, sub.ID, k, v); err != nil {
			t.Fatalf("SetSubscriptionAttribute(%s): %v", k, err)
		}
	}

	if _, err := sns.Publish(ctx, sndriver.PublishInput{
		TopicID: topic.Name, Message: msg, Attributes: attrs,
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	msgs, err := sqs.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
	if err != nil {
		t.Fatalf("ReceiveMessages: %v", err)
	}

	bodies := make([]string, len(msgs))
	for i := range msgs {
		bodies[i] = msgs[i].Body
	}

	return bodies
}

func TestSNSFilterPolicyGatesDelivery(t *testing.T) {
	attrs := map[string]string{"FilterPolicy": `{"color":["red"]}`}

	if got := snsToSQS(t, attrs, "hi", map[string]string{"color": "red"}); len(got) != 1 {
		t.Fatalf("matching attribute: delivered %d, want 1", len(got))
	}

	if got := snsToSQS(t, attrs, "hi", map[string]string{"color": "blue"}); len(got) != 0 {
		t.Fatalf("non-matching attribute: delivered %d, want 0", len(got))
	}

	if got := snsToSQS(t, attrs, "hi", nil); len(got) != 0 {
		t.Fatalf("absent attribute: delivered %d, want 0", len(got))
	}
}

// TestSNSFilterPolicyOrOperator asserts the AWS `$or` operator across message
// attributes: delivery happens when any $or branch matches. See and-or-logic.html.
func TestSNSFilterPolicyOrOperator(t *testing.T) {
	attrs := map[string]string{"FilterPolicy": `{"$or":[{"color":["red"]},{"size":["large"]}]}`}

	if got := snsToSQS(t, attrs, "hi", map[string]string{"color": "red"}); len(got) != 1 {
		t.Fatalf("first branch: delivered %d, want 1", len(got))
	}

	if got := snsToSQS(t, attrs, "hi", map[string]string{"size": "large"}); len(got) != 1 {
		t.Fatalf("second branch: delivered %d, want 1", len(got))
	}

	if got := snsToSQS(t, attrs, "hi", map[string]string{"color": "blue", "size": "small"}); len(got) != 0 {
		t.Fatalf("no branch matches: delivered %d, want 0", len(got))
	}
}

// TestSNSFilterPolicyMessageBodyRecordsArray asserts AWS's documented
// S3->SNS->SQS body-filtering pattern: a MessageBody-scope policy whose nested
// key ("Records") is an array of objects matches when any element satisfies the
// nested pattern. See sns-message-filtering / S3 event notification shape.
func TestSNSFilterPolicyMessageBodyRecordsArray(t *testing.T) {
	attrs := map[string]string{
		"FilterPolicyScope": "MessageBody",
		"FilterPolicy":      `{"Records":{"s3":{"object":{"key":[{"prefix":"obj"}]}}}}`,
	}

	body := func(key string) string {
		b, _ := json.Marshal(map[string]any{
			"Records": []any{
				map[string]any{"s3": map[string]any{"object": map[string]any{"key": key}}},
			},
		})

		return string(b)
	}

	if got := snsToSQS(t, attrs, body("obj1.txt"), nil); len(got) != 1 {
		t.Fatalf("matching S3 key prefix: delivered %d, want 1", len(got))
	}

	if got := snsToSQS(t, attrs, body("other.txt"), nil); len(got) != 0 {
		t.Fatalf("non-matching S3 key prefix: delivered %d, want 0", len(got))
	}
}

func TestSNSFilterPolicyRejectsInvalidJSON(t *testing.T) {
	ctx := context.Background()
	sns := snsprovider.New(config.NewOptions())

	topic, err := sns.CreateTopic(ctx, sndriver.TopicConfig{Name: "feed"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	sub, err := sns.Subscribe(ctx, sndriver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "sqs", Endpoint: "arn:aws:sqs:us-east-1:000000000000:inbox",
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if err := sns.SetSubscriptionAttribute(ctx, sub.ID, "FilterPolicy", `{"color":["red"]}`); err != nil {
		t.Fatalf("SetSubscriptionAttribute(valid): %v", err)
	}

	for _, raw := range []string{"notjson", "[]", "null", `"red"`, "42"} {
		if err := sns.SetSubscriptionAttribute(ctx, sub.ID, "FilterPolicy", raw); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("SetSubscriptionAttribute(FilterPolicy=%q) err = %v, want InvalidArgument", raw, err)
		}
	}

	got, err := sns.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("GetSubscription: %v", err)
	}

	if got.Attributes["FilterPolicy"] != `{"color":["red"]}` {
		t.Fatalf("FilterPolicy after rejected updates = %q, want the original policy", got.Attributes["FilterPolicy"])
	}

	for _, raw := range []string{"notjson", "[]", "null"} {
		_, err := sns.Subscribe(ctx, sndriver.SubscriptionConfig{
			TopicID: topic.Name, Protocol: "sqs", Endpoint: "arn:aws:sqs:us-east-1:000000000000:other",
			Attributes: map[string]string{"FilterPolicy": raw},
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("Subscribe(FilterPolicy=%q) err = %v, want InvalidArgument", raw, err)
		}
	}
}

func TestSNSFilterPolicyClearsOnEmptyValue(t *testing.T) {
	for _, clearValue := range []string{"", "{}", "{ }"} {
		t.Run(fmt.Sprintf("%q", clearValue), func(t *testing.T) {
			ctx := context.Background()
			opts := config.NewOptions()

			sqs := sqsprovider.New(opts)
			sns := snsprovider.New(opts)
			sns.SetSQSDeliverer(sqs)

			q, err := sqs.CreateQueue(ctx, mqdriver.QueueConfig{Name: "inbox"})
			if err != nil {
				t.Fatalf("CreateQueue: %v", err)
			}

			topic, err := sns.CreateTopic(ctx, sndriver.TopicConfig{Name: "feed"})
			if err != nil {
				t.Fatalf("CreateTopic: %v", err)
			}

			sub, err := sns.Subscribe(ctx, sndriver.SubscriptionConfig{
				TopicID: topic.Name, Protocol: "sqs", Endpoint: q.ARN,
				Attributes: map[string]string{"FilterPolicy": `{"color":["red"]}`},
			})
			if err != nil {
				t.Fatalf("Subscribe: %v", err)
			}

			if err := sns.SetSubscriptionAttribute(ctx, sub.ID, "FilterPolicy", clearValue); err != nil {
				t.Fatalf("SetSubscriptionAttribute(FilterPolicy=%q): %v", clearValue, err)
			}

			got, err := sns.GetSubscription(ctx, sub.ID)
			if err != nil {
				t.Fatalf("GetSubscription: %v", err)
			}

			if _, ok := got.Attributes["FilterPolicy"]; ok {
				t.Fatalf("FilterPolicy still present after clearing with %q: %q", clearValue, got.Attributes["FilterPolicy"])
			}

			if _, err := sns.Publish(ctx, sndriver.PublishInput{
				TopicID: topic.Name, Message: "hi", Attributes: map[string]string{"color": "blue"},
			}); err != nil {
				t.Fatalf("Publish: %v", err)
			}

			msgs, err := sqs.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
			if err != nil {
				t.Fatalf("ReceiveMessages: %v", err)
			}

			if len(msgs) != 1 {
				t.Fatalf("delivered %d after clearing the filter, want 1", len(msgs))
			}
		})
	}
}

func TestSNSSubscribeEmptyFilterPolicyDropsAttribute(t *testing.T) {
	ctx := context.Background()
	sns := snsprovider.New(config.NewOptions())

	topic, err := sns.CreateTopic(ctx, sndriver.TopicConfig{Name: "feed"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	for i, attrs := range []map[string]string{
		{"FilterPolicy": "{}"},
		{"FilterPolicy": ""},
	} {
		sub, err := sns.Subscribe(ctx, sndriver.SubscriptionConfig{
			TopicID: topic.Name, Protocol: "sqs",
			Endpoint:   fmt.Sprintf("arn:aws:sqs:us-east-1:000000000000:inbox-%d", i),
			Attributes: attrs,
		})
		if err != nil {
			t.Fatalf("Subscribe(%v): %v", attrs, err)
		}

		got, err := sns.GetSubscription(ctx, sub.ID)
		if err != nil {
			t.Fatalf("GetSubscription: %v", err)
		}

		if _, ok := got.Attributes["FilterPolicy"]; ok {
			t.Fatalf("Subscribe(%v) stored FilterPolicy %q, want it dropped", attrs, got.Attributes["FilterPolicy"])
		}
	}
}

func TestSNSRawMessageDelivery(t *testing.T) {
	attrs := map[string]string{"RawMessageDelivery": "true"}

	got := snsToSQS(t, attrs, "hello-raw", map[string]string{"env": "prod"})
	if len(got) != 1 {
		t.Fatalf("delivered %d, want 1", len(got))
	}

	if got[0] != "hello-raw" {
		t.Fatalf("raw delivery body = %q, want %q", got[0], "hello-raw")
	}

	// A non-raw subscription still receives the Notification envelope.
	env := snsToSQS(t, nil, "hello-env", nil)
	if len(env) != 1 {
		t.Fatalf("envelope delivery count = %d, want 1", len(env))
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(env[0]), &parsed); err != nil || parsed["Type"] != "Notification" {
		t.Fatalf("non-raw body should be the Notification envelope: %s", env[0])
	}
}
