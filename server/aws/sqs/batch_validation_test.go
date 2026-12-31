package sqs_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// mustCreateQueue creates a standard queue and returns its URL.
func mustCreateQueue(t *testing.T, client *awssqs.Client, name string) string {
	t.Helper()

	out, err := client.CreateQueue(context.Background(), &awssqs.CreateQueueInput{QueueName: aws.String(name)})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	return aws.ToString(out.QueueUrl)
}

// TestSDKSendMessageBatchDuplicateIDs covers finding 1: two entries sharing an Id
// must reject the whole batch with BatchEntryIdsNotDistinct and enqueue nothing.
func TestSDKSendMessageBatchDuplicateIDs(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()
	url := mustCreateQueue(t, client, "dup-batch")

	_, err := client.SendMessageBatch(ctx, &awssqs.SendMessageBatchInput{
		QueueUrl: aws.String(url),
		Entries: []types.SendMessageBatchRequestEntry{
			{Id: aws.String("a"), MessageBody: aws.String("body-a")},
			{Id: aws.String("a"), MessageBody: aws.String("body-b")},
		},
	})
	// SQS carries the "awsQueryCompatible" trait: aws-sdk-go-v2 overrides
	// ErrorCode() to the legacy Query-protocol code from the X-Amzn-Query-Error
	// header, not the AwsJson1_0 shape name.
	const wantCode = "AWS.SimpleQueueService.BatchEntryIdsNotDistinct"
	if code := apiErrorCode(t, err); code != wantCode {
		t.Fatalf("error code = %q, want %s", code, wantCode)
	}

	// The batch must enqueue nothing.
	recv, err := client.ReceiveMessage(ctx, &awssqs.ReceiveMessageInput{
		QueueUrl:            aws.String(url),
		MaxNumberOfMessages: 10,
	})
	if err != nil {
		t.Fatalf("ReceiveMessage: %v", err)
	}

	if len(recv.Messages) != 0 {
		t.Fatalf("received %d messages, want 0 (rejected batch must enqueue nothing)", len(recv.Messages))
	}
}

// TestSDKSendMessageBatchTooManyEntries covers finding 2: more than 10 entries
// must reject with TooManyEntriesInBatchRequest.
func TestSDKSendMessageBatchTooManyEntries(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()
	url := mustCreateQueue(t, client, "too-many")

	entries := make([]types.SendMessageBatchRequestEntry, 11)
	for i := range entries {
		entries[i] = types.SendMessageBatchRequestEntry{
			Id:          aws.String(fmt.Sprintf("id-%d", i)),
			MessageBody: aws.String(fmt.Sprintf("body-%d", i)),
		}
	}

	_, err := client.SendMessageBatch(ctx, &awssqs.SendMessageBatchInput{
		QueueUrl: aws.String(url),
		Entries:  entries,
	})
	// See TestSDKSendMessageBatchDuplicateIDs: ErrorCode() resolves to the
	// awsQueryCompatible legacy code, not the AwsJson1_0 shape name.
	const wantCode = "AWS.SimpleQueueService.TooManyEntriesInBatchRequest"
	if code := apiErrorCode(t, err); code != wantCode {
		t.Fatalf("error code = %q, want %s", code, wantCode)
	}
}

// TestSDKSendMessageBatchTooLong covers the aggregate 1 MiB batch limit even
// when every entry is individually within the queue's MaximumMessageSize.
func TestSDKSendMessageBatchTooLong(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()
	url := mustCreateQueue(t, client, "too-long-batch")

	_, err := client.SendMessageBatch(ctx, &awssqs.SendMessageBatchInput{
		QueueUrl: aws.String(url),
		Entries: []types.SendMessageBatchRequestEntry{
			{Id: aws.String("a"), MessageBody: aws.String(strings.Repeat("a", 600000))},
			{Id: aws.String("b"), MessageBody: aws.String(strings.Repeat("b", 600000))},
		},
	})
	const wantCode = "AWS.SimpleQueueService.BatchRequestTooLong"
	if code := apiErrorCode(t, err); code != wantCode {
		t.Fatalf("error code = %q, want %s", code, wantCode)
	}

	recv, err := client.ReceiveMessage(ctx, &awssqs.ReceiveMessageInput{
		QueueUrl:            aws.String(url),
		MaxNumberOfMessages: 10,
	})
	if err != nil {
		t.Fatalf("ReceiveMessage: %v", err)
	}

	if len(recv.Messages) != 0 {
		t.Fatalf("received %d messages, want 0 (rejected batch must enqueue nothing)", len(recv.Messages))
	}
}

// TestSDKSendMessageBatchTooLongFromAttributes covers the 1 MiB aggregate
// limit counting user message attribute names, data types, and values.
func TestSDKSendMessageBatchTooLongFromAttributes(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()
	url := mustCreateQueue(t, client, "too-long-attrs-batch")

	attrs := map[string]types.MessageAttributeValue{
		"x": {
			DataType:    aws.String("String"),
			StringValue: aws.String("abcdef"),
		},
	}
	_, err := client.SendMessageBatch(ctx, &awssqs.SendMessageBatchInput{
		QueueUrl: aws.String(url),
		Entries: []types.SendMessageBatchRequestEntry{
			{Id: aws.String("a"), MessageBody: aws.String(strings.Repeat("a", 524280)), MessageAttributes: attrs},
			{Id: aws.String("b"), MessageBody: aws.String(strings.Repeat("b", 524280)), MessageAttributes: attrs},
		},
	})
	const wantCode = "AWS.SimpleQueueService.BatchRequestTooLong"
	if code := apiErrorCode(t, err); code != wantCode {
		t.Fatalf("error code = %q, want %s", code, wantCode)
	}

	recv, err := client.ReceiveMessage(ctx, &awssqs.ReceiveMessageInput{
		QueueUrl:            aws.String(url),
		MaxNumberOfMessages: 10,
	})
	if err != nil {
		t.Fatalf("ReceiveMessage: %v", err)
	}

	if len(recv.Messages) != 0 {
		t.Fatalf("received %d messages, want 0 (rejected batch must enqueue nothing)", len(recv.Messages))
	}
}

// TestSDKSendMessageBatchEmpty covers finding 3: an empty batch must reject with
// EmptyBatchRequest across all three batch operations.
func TestSDKSendMessageBatchEmpty(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()
	url := mustCreateQueue(t, client, "empty-batch")

	// See TestSDKSendMessageBatchDuplicateIDs: ErrorCode() resolves to the
	// awsQueryCompatible legacy code, not the AwsJson1_0 shape name.
	const wantCode = "AWS.SimpleQueueService.EmptyBatchRequest"

	_, sendErr := client.SendMessageBatch(ctx, &awssqs.SendMessageBatchInput{
		QueueUrl: aws.String(url),
		Entries:  []types.SendMessageBatchRequestEntry{},
	})
	if code := apiErrorCode(t, sendErr); code != wantCode {
		t.Fatalf("SendMessageBatch error code = %q, want %s", code, wantCode)
	}

	_, delErr := client.DeleteMessageBatch(ctx, &awssqs.DeleteMessageBatchInput{
		QueueUrl: aws.String(url),
		Entries:  []types.DeleteMessageBatchRequestEntry{},
	})
	if code := apiErrorCode(t, delErr); code != wantCode {
		t.Fatalf("DeleteMessageBatch error code = %q, want %s", code, wantCode)
	}

	_, visErr := client.ChangeMessageVisibilityBatch(ctx, &awssqs.ChangeMessageVisibilityBatchInput{
		QueueUrl: aws.String(url),
		Entries:  []types.ChangeMessageVisibilityBatchRequestEntry{},
	})
	if code := apiErrorCode(t, visErr); code != wantCode {
		t.Fatalf("ChangeMessageVisibilityBatch error code = %q, want %s", code, wantCode)
	}
}

// TestSDKCreateQueueAttributeOutOfRange covers finding 4: an out-of-range numeric
// queue attribute must reject with InvalidAttributeValue at CreateQueue time.
func TestSDKCreateQueueAttributeOutOfRange(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{
		QueueName:  aws.String("bad-vt"),
		Attributes: map[string]string{"VisibilityTimeout": "99999"},
	})
	if code := apiErrorCode(t, err); code != "InvalidAttributeValue" {
		t.Fatalf("error code = %q, want InvalidAttributeValue", code)
	}
}

// TestSDKSetQueueAttributesOutOfRange covers finding 4: SetQueueAttributes must
// reject an out-of-range value with InvalidAttributeValue.
func TestSDKSetQueueAttributesOutOfRange(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()
	url := mustCreateQueue(t, client, "set-attr-range")

	cases := map[string]string{
		"DelaySeconds":           "901",
		"MessageRetentionPeriod": "30",
		"MaximumMessageSize":     "512",
		"VisibilityTimeout":      "99999",
	}

	for name, value := range cases {
		_, err := client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
			QueueUrl:   aws.String(url),
			Attributes: map[string]string{name: value},
		})
		if code := apiErrorCode(t, err); code != "InvalidAttributeValue" {
			t.Fatalf("%s=%s: error code = %q, want InvalidAttributeValue", name, value, code)
		}
	}
}

// TestSDKKmsDataKeyReusePeriodRange guards fix #8: KmsDataKeyReusePeriodSeconds
// must reject values outside [60, 86400] with InvalidAttributeValue and accept the
// boundaries, on both CreateQueue and SetQueueAttributes.
func TestSDKKmsDataKeyReusePeriodRange(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	cases := []struct {
		value   string
		wantErr bool
	}{
		{"59", true},
		{"60", false},
		{"86400", false},
		{"86401", true},
	}

	for _, tc := range cases {
		attrs := map[string]string{"KmsDataKeyReusePeriodSeconds": tc.value}

		_, createErr := client.CreateQueue(ctx, &awssqs.CreateQueueInput{
			QueueName:  aws.String(fmt.Sprintf("kms-create-%s", tc.value)),
			Attributes: attrs,
		})
		if tc.wantErr {
			if code := apiErrorCode(t, createErr); code != "InvalidAttributeValue" {
				t.Fatalf("CreateQueue KmsDataKeyReusePeriodSeconds=%s: code = %q, want InvalidAttributeValue", tc.value, code)
			}
		} else if createErr != nil {
			t.Fatalf("CreateQueue KmsDataKeyReusePeriodSeconds=%s: unexpected error %v", tc.value, createErr)
		}

		url := mustCreateQueue(t, client, fmt.Sprintf("kms-set-%s", tc.value))

		_, setErr := client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
			QueueUrl:   aws.String(url),
			Attributes: attrs,
		})
		if tc.wantErr {
			if code := apiErrorCode(t, setErr); code != "InvalidAttributeValue" {
				t.Fatalf("SetQueueAttributes KmsDataKeyReusePeriodSeconds=%s: code = %q, want InvalidAttributeValue", tc.value, code)
			}
		} else if setErr != nil {
			t.Fatalf("SetQueueAttributes KmsDataKeyReusePeriodSeconds=%s: unexpected error %v", tc.value, setErr)
		}
	}
}

// TestSDKSetQueueAttributesInRange guards the happy path: valid values still apply.
func TestSDKSetQueueAttributesInRange(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()
	url := mustCreateQueue(t, client, "set-attr-ok")

	if _, err := client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
		QueueUrl:   aws.String(url),
		Attributes: map[string]string{"VisibilityTimeout": "60", "DelaySeconds": "10"},
	}); err != nil {
		t.Fatalf("SetQueueAttributes with valid values: %v", err)
	}
}
