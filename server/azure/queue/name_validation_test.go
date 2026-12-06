package queue_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
)

func hasErrorCode(err error, code string) bool {
	var respErr *azcore.ResponseError

	return errors.As(err, &respErr) && respErr.ErrorCode == code
}

// Create Queue rejects names outside the Azure naming rules with 400
// InvalidResourceName instead of creating the queue.
func TestSDKCreateQueueInvalidName(t *testing.T) {
	svc, _ := newFullServerClient(t)
	ctx := context.Background()

	for _, name := range []string{"Bad_Q", "ab", "-lead", "dou--ble", "trail-"} {
		_, err := svc.CreateQueue(ctx, name, nil)
		if !hasErrorCode(err, "InvalidResourceName") {
			t.Errorf("create queue %q: want InvalidResourceName, got %v", name, err)
		}
	}

	if _, err := svc.CreateQueue(ctx, "good-queue1", nil); err != nil {
		t.Errorf("create valid queue: %v", err)
	}
}
