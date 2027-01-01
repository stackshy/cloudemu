package queue_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestMessageTimesFollowProviderClock: InsertionTime and TimeNextVisible on
// Put Message and Get Messages come from the provider clock, and a message
// that never expires reports the maximal DateTime.
func TestMessageTimesFollowProviderClock(t *testing.T) {
	now := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)
	fc := config.NewFakeClock(now)
	cloudP := cloudemu.NewAzure(config.WithClock(fc))

	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{QueueStorage: cloudP.QueueStorage}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	opts := &azqueue.ClientOptions{ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}}}

	svc, err := azqueue.NewServiceClientWithNoCredential(ts.URL+"/", opts)
	if err != nil {
		t.Fatalf("NewServiceClientWithNoCredential: %v", err)
	}

	if _, err = svc.CreateQueue(ctx, "clockq", nil); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	q := svc.NewQueueClient("clockq")

	enq, err := q.EnqueueMessage(ctx, "hello", &azqueue.EnqueueMessageOptions{
		VisibilityTimeout: to.Ptr(int32(10)), TimeToLive: to.Ptr(int32(-1)),
	})
	if err != nil {
		t.Fatalf("EnqueueMessage: %v", err)
	}

	sent := enq.Messages[0]
	wantTime(t, "enqueue InsertionTime", sent.InsertionTime, now)
	wantTime(t, "enqueue TimeNextVisible", sent.TimeNextVisible, now.Add(10*time.Second))
	wantTime(t, "enqueue ExpirationTime", sent.ExpirationTime, time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC))

	fc.Advance(15 * time.Second)

	deq, err := q.DequeueMessages(ctx, &azqueue.DequeueMessagesOptions{VisibilityTimeout: to.Ptr(int32(30))})
	if err != nil {
		t.Fatalf("DequeueMessages: %v", err)
	}

	if len(deq.Messages) != 1 {
		t.Fatalf("DequeueMessages returned %d messages, want 1", len(deq.Messages))
	}

	got := deq.Messages[0]
	wantTime(t, "dequeue InsertionTime", got.InsertionTime, now)
	wantTime(t, "dequeue TimeNextVisible", got.TimeNextVisible, now.Add(45*time.Second))
}

func wantTime(t *testing.T, what string, got *time.Time, want time.Time) {
	t.Helper()

	if got == nil || !got.Equal(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}
