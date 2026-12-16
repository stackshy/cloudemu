package sqs_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
)

func TestSDKRejectInvalidAttributeName(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	bad := []string{"Bogus", "QueueArn", "All", "ApproximateNumberOfMessages"}

	for i, name := range bad {
		t.Run("CreateQueue/"+name, func(t *testing.T) {
			qn := fmt.Sprintf("bad-attr-cq-%d", i)
			_, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{
				QueueName:  aws.String(qn),
				Attributes: map[string]string{name: "1"},
			})
			if code := apiErrorCode(t, err); code != "InvalidAttributeName" {
				t.Fatalf("code = %q, want InvalidAttributeName", code)
			}
			// no side effect: the queue must not exist
			if _, err := client.GetQueueUrl(ctx, &awssqs.GetQueueUrlInput{QueueName: aws.String(qn)}); err == nil {
				t.Fatal("queue was created despite an invalid attribute")
			}
		})

		t.Run("SetQueueAttributes/"+name, func(t *testing.T) {
			url := mustCreateQueue(t, client, fmt.Sprintf("bad-attr-sq-%d", i))
			_, err := client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
				QueueUrl:   aws.String(url),
				Attributes: map[string]string{name: "1"},
			})
			if code := apiErrorCode(t, err); code != "InvalidAttributeName" {
				t.Fatalf("code = %q, want InvalidAttributeName", code)
			}
		})
	}
}

func TestSDKCreateQueueAcceptsAllWritableAttributes(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	cases := []struct {
		name, value string
		fifo        bool
	}{
		{"DelaySeconds", "0", false},
		{"MaximumMessageSize", "1024", false},
		{"MessageRetentionPeriod", "60", false},
		{"Policy", `{"Version":"2012-10-17","Statement":[]}`, false},
		{"ReceiveMessageWaitTimeSeconds", "0", false},
		{"VisibilityTimeout", "0", false},
		{"KmsMasterKeyId", "alias/aws/sqs", false},
		{"KmsDataKeyReusePeriodSeconds", "60", false},
		{"SqsManagedSseEnabled", "true", false},
		{"RedriveAllowPolicy", `{"redrivePermission":"denyAll"}`, false},
		{"FifoQueue", "true", true},
		{"ContentBasedDeduplication", "true", true},
		{"DeduplicationScope", "messageGroup", true},
		{"FifoThroughputLimit", "perMessageGroupId", true},
		// RedrivePolicy intentionally omitted: it needs a real DLQ ARN; covered elsewhere.
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			qn := fmt.Sprintf("ok-attr-%d", i)
			attrs := map[string]string{tc.name: tc.value}
			if tc.fifo {
				qn += ".fifo"
				attrs["FifoQueue"] = "true"
			}
			_, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{
				QueueName:  aws.String(qn),
				Attributes: attrs,
			})
			if err != nil {
				t.Fatalf("CreateQueue with %s: %v", tc.name, err)
			}
		})
	}
}
