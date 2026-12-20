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
		extra       map[string]string
	}{
		{"DelaySeconds", "0", false, nil},
		{"MaximumMessageSize", "1024", false, nil},
		{"MessageRetentionPeriod", "60", false, nil},
		{"Policy", `{"Version":"2012-10-17","Statement":[]}`, false, nil},
		{"ReceiveMessageWaitTimeSeconds", "0", false, nil},
		{"VisibilityTimeout", "0", false, nil},
		{"KmsMasterKeyId", "alias/aws/sqs", false, nil},
		{"KmsDataKeyReusePeriodSeconds", "60", false, nil},
		{"SqsManagedSseEnabled", "true", false, nil},
		{"RedriveAllowPolicy", `{"redrivePermission":"denyAll"}`, false, nil},
		{"FifoQueue", "true", true, nil},
		{"ContentBasedDeduplication", "true", true, nil},
		{"DeduplicationScope", "messageGroup", true, nil},
		{"FifoThroughputLimit", "perMessageGroupId", true, map[string]string{"DeduplicationScope": "messageGroup"}},
		// RedrivePolicy intentionally omitted: it needs a real DLQ ARN; covered elsewhere.
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			qn := fmt.Sprintf("ok-attr-%d", i)
			attrs := make(map[string]string, len(tc.extra)+2)

			for k, v := range tc.extra {
				attrs[k] = v
			}

			attrs[tc.name] = tc.value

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

func TestSDKRejectsFifoOnlyAttributesOnStandardQueue(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	cases := []struct {
		name, value string
	}{
		{"ContentBasedDeduplication", "true"},
		{"DeduplicationScope", "messageGroup"},
		{"FifoThroughputLimit", "perMessageGroupId"},
	}

	for i, tc := range cases {
		t.Run("CreateQueue/"+tc.name, func(t *testing.T) {
			qn := fmt.Sprintf("standard-attr-cq-%d", i)
			_, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{
				QueueName:  aws.String(qn),
				Attributes: map[string]string{tc.name: tc.value},
			})
			if code := apiErrorCode(t, err); code != "InvalidAttributeName" {
				t.Fatalf("code = %q, want InvalidAttributeName", code)
			}
			if _, err := client.GetQueueUrl(ctx, &awssqs.GetQueueUrlInput{QueueName: aws.String(qn)}); err == nil {
				t.Fatal("queue was created despite a FIFO-only attribute")
			}
		})

		t.Run("SetQueueAttributes/"+tc.name, func(t *testing.T) {
			url := mustCreateQueue(t, client, fmt.Sprintf("standard-attr-sq-%d", i))
			_, err := client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
				QueueUrl:   aws.String(url),
				Attributes: map[string]string{tc.name: tc.value},
			})
			if code := apiErrorCode(t, err); code != "InvalidAttributeName" {
				t.Fatalf("code = %q, want InvalidAttributeName", code)
			}
		})
	}
}

func TestSDKRejectsFifoQueueOnSetQueueAttributes(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	standardURL := mustCreateQueue(t, client, "fifo-attr-set-standard")

	fifo, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{
		QueueName:  aws.String("fifo-attr-set.fifo"),
		Attributes: map[string]string{"FifoQueue": "true"},
	})
	if err != nil {
		t.Fatalf("CreateQueue(fifo): %v", err)
	}

	for _, tc := range []struct {
		name string
		url  *string
	}{
		{"standard", aws.String(standardURL)},
		{"fifo", fifo.QueueUrl},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
				QueueUrl:   tc.url,
				Attributes: map[string]string{"FifoQueue": "true"},
			})
			if code := apiErrorCode(t, err); code != "InvalidAttributeName" {
				t.Fatalf("code = %q, want InvalidAttributeName", code)
			}
		})
	}
}

func TestSDKAllowsFifoOnlyAttributesOnFifoQueueSet(t *testing.T) {
	client, _ := newSDKClient(t)
	ctx := context.Background()

	fifo, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{
		QueueName:  aws.String("fifo-attr-allow-set.fifo"),
		Attributes: map[string]string{"FifoQueue": "true"},
	})
	if err != nil {
		t.Fatalf("CreateQueue(fifo): %v", err)
	}

	if _, err := client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
		QueueUrl: fifo.QueueUrl,
		Attributes: map[string]string{
			"ContentBasedDeduplication": "true",
			"DeduplicationScope":        "messageGroup",
			"FifoThroughputLimit":       "perMessageGroupId",
		},
	}); err != nil {
		t.Fatalf("SetQueueAttributes(fifo): %v", err)
	}
}
