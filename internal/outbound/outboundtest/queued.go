// Package outboundtest checks how a service sends requests to a user's
// endpoint: in the background, and never for a state that is gone.
package outboundtest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const (
	// publishLimit is how long a call that only queues deliveries may take.
	publishLimit = time.Second
	// eventLimit is how long the test waits for something to happen.
	eventLimit = 5 * time.Second
	// quiet is how long the test watches that nothing arrives anymore.
	quiet = 100 * time.Millisecond
	poll  = 5 * time.Millisecond
)

// Endpoint is an endpoint that takes requests and never answers them.
type Endpoint struct {
	URL string

	arrived, open atomic.Int32
}

// Hang starts an Endpoint.
func Hang(t *testing.T) *Endpoint {
	t.Helper()

	e := &Endpoint{}
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The server sees the sender hang up only after it read the body.
		_, _ = io.Copy(io.Discard, r.Body)

		e.open.Add(1)
		e.arrived.Add(1)

		defer e.open.Add(-1)

		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))

	t.Cleanup(func() {
		cancel()
		srv.Close()
	})

	e.URL = srv.URL

	return e
}

// WaitArrived waits until n requests reached e.
func (e *Endpoint) WaitArrived(t *testing.T, n int32) {
	t.Helper()

	waitFor(t, "requests at the endpoint", func() bool { return e.arrived.Load() >= n })
}

// CheckQueued runs publish, which sends more than workers deliveries to e. It
// returns while they hang, and at most workers of them are open. Once stop
// returned, the open ones are canceled and none of the others is sent.
func CheckQueued(t *testing.T, e *Endpoint, workers int, publish func(), stop func() error) {
	t.Helper()

	want := e.arrived.Load() + int32(workers) //nolint:gosec // a small worker count
	start := time.Now()

	publish()

	if took := time.Since(start); took > publishLimit {
		t.Fatalf("the publish took %v while the endpoint hangs, want at most %v", took, publishLimit)
	}

	e.WaitArrived(t, want)

	stopped := make(chan error, 1)

	go func() { stopped <- stop() }()

	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
	case <-time.After(eventLimit):
		t.Fatal("stop waits for a delivery that hangs")
	}

	waitFor(t, "the open deliveries to be canceled", func() bool { return e.open.Load() == 0 })
	time.Sleep(quiet)

	if got := e.arrived.Load(); got != want {
		t.Fatalf("%d deliveries reached the endpoint, want the %d of the workers", got, want)
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()

	for deadline := time.Now().Add(eventLimit); !done(); time.Sleep(poll) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
