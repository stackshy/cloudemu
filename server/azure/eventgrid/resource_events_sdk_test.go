package eventgrid_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
)

// TestSDKResourceEventsStopWhenProviderCloses: a Resource Manager event is
// delivered in the background by the provider, so closing the provider, as a
// reset or shutdown does, cancels a delivery in flight, and a write after the
// close delivers nothing.
func TestSDKResourceEventsStopWhenProviderCloses(t *testing.T) {
	ctx := context.Background()
	s := newBlobEGServer(t)

	var calls atomic.Int32

	done := make(chan struct{})
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)

		calls.Add(1)

		select {
		case <-r.Context().Done():
		case <-done:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(func() {
		close(done)
		hook.Close()
	})

	poller, err := s.scoped.BeginCreateOrUpdate(ctx, rgScope, "rm", armeventgrid.EventSubscription{
		Properties: &armeventgrid.EventSubscriptionProperties{
			Destination: hookSubscription(hook.URL).Properties.Destination,
			Filter: &armeventgrid.EventSubscriptionFilter{
				IncludedEventTypes: []*string{to.Ptr("Microsoft.Resources.ResourceWriteSuccess")},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create resource group subscription: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("resource group subscription poll: %v", err)
	}

	ensureStorageAccount(t, s.ts, "egclose1")

	for deadline := time.Now().Add(5 * time.Second); calls.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the resource event was not delivered")
		}
	}

	closed := make(chan error, 1)

	go func() { closed <- s.closer.Close() }()

	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return: a delivery outlived it")
	}

	got := calls.Load()

	ensureStorageAccount(t, s.ts, "egclose2")
	time.Sleep(200 * time.Millisecond)

	if n := calls.Load(); n != got {
		t.Fatalf("%d resource events delivered after Close", n-got)
	}
}
