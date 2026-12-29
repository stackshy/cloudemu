package sqs_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// TestSDKSQSDeleteMessageMalformedHandle asserts a receipt handle no receive
// issued is rejected with ReceiptHandleIsInvalid, while a stale handle of a
// deleted message stays an idempotent no-op (200).
func TestSDKSQSDeleteMessageMalformedHandle(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	q, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: aws.String("del-malformed-q")})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	for _, bad := range []string{"!!!not-a-handle!!!", "not-a-handle"} {
		_, err = client.DeleteMessage(ctx, &awssqs.DeleteMessageInput{QueueUrl: q.QueueUrl, ReceiptHandle: aws.String(bad)})
		if code := apiErrorCode(t, err); code != "ReceiptHandleIsInvalid" {
			t.Fatalf("handle %q: error code = %q, want ReceiptHandleIsInvalid", bad, code)
		}
	}

	handle := receivedHandle(ctx, t, client, q.QueueUrl)

	// The second delete uses a stale handle and is still a success.
	for range 2 {
		if _, err := client.DeleteMessage(ctx, &awssqs.DeleteMessageInput{
			QueueUrl: q.QueueUrl, ReceiptHandle: aws.String(handle),
		}); err != nil {
			t.Fatalf("DeleteMessage with an issued handle: %v", err)
		}
	}
}

// TestSDKSQSDeleteMessageBatchMalformedHandle: a batch entry with a handle no
// receive issued fails alone with ReceiptHandleIsInvalid and SenderFault, as
// in SQS, while the other entries succeed.
func TestSDKSQSDeleteMessageBatchMalformedHandle(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	q, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: aws.String("del-batch-malformed-q")})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	handle := receivedHandle(ctx, t, client, q.QueueUrl)

	out, err := client.DeleteMessageBatch(ctx, &awssqs.DeleteMessageBatchInput{
		QueueUrl: q.QueueUrl,
		Entries: []types.DeleteMessageBatchRequestEntry{
			{Id: aws.String("ok"), ReceiptHandle: aws.String(handle)},
			{Id: aws.String("bad"), ReceiptHandle: aws.String("not-a-handle")},
		},
	})
	if err != nil {
		t.Fatalf("DeleteMessageBatch: %v", err)
	}

	if len(out.Successful) != 1 || aws.ToString(out.Successful[0].Id) != "ok" {
		t.Fatalf("Successful = %+v, want only ok", out.Successful)
	}

	if len(out.Failed) != 1 {
		t.Fatalf("Failed = %+v, want one entry", out.Failed)
	}

	f := out.Failed[0]
	if aws.ToString(f.Id) != "bad" || aws.ToString(f.Code) != "ReceiptHandleIsInvalid" || !f.SenderFault {
		t.Fatalf("Failed[0] = {Id:%s Code:%s SenderFault:%v}, want bad ReceiptHandleIsInvalid true",
			aws.ToString(f.Id), aws.ToString(f.Code), f.SenderFault)
	}
}

// receivedHandle sends a message to queueURL and returns the receipt handle
// of receiving it.
func receivedHandle(ctx context.Context, t *testing.T, client *awssqs.Client, queueURL *string) string {
	t.Helper()

	if _, err := client.SendMessage(ctx, &awssqs.SendMessageInput{QueueUrl: queueURL, MessageBody: aws.String("m")}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	got, err := client.ReceiveMessage(ctx, &awssqs.ReceiveMessageInput{QueueUrl: queueURL, MaxNumberOfMessages: 1})
	if err != nil || len(got.Messages) != 1 {
		t.Fatalf("ReceiveMessage: %v, %d messages", err, len(got.Messages))
	}

	return aws.ToString(got.Messages[0].ReceiptHandle)
}
