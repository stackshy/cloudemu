package eventgrid_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
)

// TestSDKResourceEventsStopWhenProviderCloses: a Resource Manager event is
// delivered in the background by the provider, so closing the provider, as a
// reset or shutdown does, cancels a delivery in flight, and no delivery
// starts after Close returns. A delivery the provider sent before Close may
// still reach the hook after it, so the test counts only the event of a
// write made after Close.
func TestSDKResourceEventsStopWhenProviderCloses(t *testing.T) {
	ctx := context.Background()
	s := newBlobEGServer(t)

	var afterClose atomic.Int32

	inFlight := make(chan struct{})
	done := make(chan struct{})

	var once sync.Once

	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isValidation(r) {
			return
		}

		body, _ := io.ReadAll(r.Body)

		switch {
		case bytes.Contains(body, []byte("egclose2")):
			afterClose.Add(1)
		case bytes.Contains(body, []byte("egclose1")):
			once.Do(func() { close(inFlight) })
		}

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

	// The egclose1 delivery holds the hook until its request is canceled, so
	// Close runs with that delivery in flight.
	ensureStorageAccount(t, s.ts, "egclose1")

	select {
	case <-inFlight:
	case <-time.After(5 * time.Second):
		t.Fatal("the resource event of egclose1 was not delivered")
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

	ensureStorageAccount(t, s.ts, "egclose2")
	time.Sleep(500 * time.Millisecond)

	if n := afterClose.Load(); n != 0 {
		t.Fatalf("%d resource events of a write after Close were delivered", n)
	}
}
