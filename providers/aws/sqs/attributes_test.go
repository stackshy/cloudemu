package sqs

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestQueueAttributeRules(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	q := createStdQueue(m, "std")

	create := func(attrs map[string]string) func() error {
		return func() error {
			_, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "new", Attributes: attrs})

			return err
		}
	}
	set := func(attrs map[string]string) func() error {
		return func() error { return m.SetQueueAttributesRaw(ctx, q.URL, attrs) }
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "create unknown", Reason: "InvalidAttributeName", Message: "Unknown Attribute Nope.", Call: create(map[string]string{"Nope": "1"})},
		{Name: "create FIFO only", Reason: "InvalidAttributeName", Message: "Unknown Attribute DeduplicationScope.",
			Call: create(map[string]string{"DeduplicationScope": "queue"})},
		{Name: "create range", Reason: "InvalidAttributeValue", Message: "Invalid value for the parameter DelaySeconds.",
			Call: create(map[string]string{"DelaySeconds": "901"})},
		{Name: "create not a number", Reason: "InvalidAttributeValue", Message: "Invalid value for the parameter VisibilityTimeout.",
			Call: create(map[string]string{"VisibilityTimeout": "x"})},
		{Name: "set create only", Reason: "InvalidAttributeName", Message: "Unknown Attribute FifoQueue.",
			Call: set(map[string]string{"FifoQueue": "true"})},
		{Name: "set range", Reason: "InvalidAttributeValue", Message: "Invalid value for the parameter MessageRetentionPeriod.",
			Call: set(map[string]string{"DelaySeconds": "5", "MessageRetentionPeriod": "59"})},
	})

	attrs, err := m.GetQueueAttributes(ctx, q.URL)
	requireNoError(t, err)

	if attrs.DelaySeconds != 0 {
		t.Errorf("a refused update set DelaySeconds to %d", attrs.DelaySeconds)
	}
}

func TestBatchRules(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	q := createStdQueue(m, "std")

	send := func(entries ...driver.BatchSendEntry) func() error {
		return func() error {
			_, err := m.SendMessageBatch(ctx, q.URL, entries)

			return err
		}
	}
	trace := func(name, dataType string) map[string]driver.MessageAttributeValue {
		return map[string]driver.MessageAttributeValue{name: {DataType: dataType, StringValue: "v"}}
	}

	const (
		empty    = "The batch request doesn't contain any entries."
		tooMany  = "Maximum number of entries per request are 10. You have sent 11."
		repeated = "Id e repeated."
		badName  = "Message system attribute name 'X' is invalid. The only valid message system attribute is 'AWSTraceHeader'."
	)

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "send none", Reason: "EmptyBatchRequest", Message: empty, Call: send()},
		{Name: "send too many", Reason: "TooManyEntriesInBatchRequest", Message: tooMany, Call: send(make([]driver.BatchSendEntry, 11)...)},
		{Name: "send repeated", Reason: "BatchEntryIdsNotDistinct", Message: repeated,
			Call: send(driver.BatchSendEntry{ID: "e", Body: "a"}, driver.BatchSendEntry{ID: "e", Body: "b"})},
		{Name: "send system attribute", Message: badName,
			Call: send(driver.BatchSendEntry{ID: "a", Body: "a"}, driver.BatchSendEntry{ID: "b", Body: "b", SystemAttributes: trace("X", "String")})},
		{Name: "send one system attribute", Message: "The message system attribute 'AWSTraceHeader' must have data type 'String'.",
			Call: func() error {
				_, err := m.SendMessage(ctx, driver.SendMessageInput{
					QueueURL: q.URL, Body: "a", SystemAttributes: trace("AWSTraceHeader", "Number"),
				})

				return err
			}},
		{Name: "delete none", Reason: "EmptyBatchRequest", Message: empty, Call: func() error {
			_, err := m.DeleteMessageBatch(ctx, q.URL, nil)

			return err
		}},
		{Name: "visibility repeated", Reason: "BatchEntryIdsNotDistinct", Message: repeated, Call: func() error {
			_, err := m.ChangeVisibilityBatch(ctx, q.URL, []driver.BatchVisibilityEntry{{ID: "e"}, {ID: "e"}})

			return err
		}},
	})

	if _, err := m.GetQueueURL(ctx, "none"); !cerrors.IsNotFound(err) || cerrors.Message(err) != "queue not found: none" {
		t.Errorf("GetQueueURL: err = %v, want not found", err)
	}

	info, err := m.GetQueueInfo(ctx, q.URL)
	requireNoError(t, err)
	assertEqual(t, 0, info.ApproxMessageCount)
}

func TestChangeVisibilityBatch(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	q := createStdQueue(m, "std")

	_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "a"})
	requireNoError(t, err)

	msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1, VisibilityTimeout: 30})
	requireNoError(t, err)

	res, err := m.ChangeVisibilityBatch(ctx, q.URL, []driver.BatchVisibilityEntry{
		{ID: "good", ReceiptHandle: msgs[0].ReceiptHandle}, {ID: "bad", ReceiptHandle: "none"},
	})
	requireNoError(t, err)

	if len(res.Successful) != 1 || res.Successful[0] != "good" || len(res.Failed) != 1 || res.Failed[0].Code != "ReceiptHandleIsInvalid" {
		t.Errorf("result = %+v", res)
	}
}
