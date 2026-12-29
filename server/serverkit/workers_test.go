package serverkit

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awseb "github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const (
	workerResets      = 10
	workerEventsRound = 100
	// workerSlack is how many goroutines above the baseline the emulator may
	// hold after the resets (HTTP keep-alive and timer goroutines).
	workerSlack     = 40
	workerSettle    = 3 * time.Second
	workerSinkGrace = 100 * time.Millisecond
)

// TestRebuildStopsBackgroundWork resets the emulator ten times, each time
// with API destination deliveries held open by an endpoint that never
// answers. The goroutines of each replaced state end, so their number does
// not grow with the resets, and no delivery reaches the endpoint after the
// last reset.
func TestRebuildStopsBackgroundWork(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}, Admin: true,
	})

	sink := newHangingSink(t)

	ts := httptest.NewServer(app.backends[providerAWS])
	t.Cleanup(ts.Close)

	eb := awseb.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""))
	base := runtime.NumGoroutine()

	if err := resetWithBackgroundWork(t, app, eb, sink, base); err != nil {
		t.Fatal(err)
	}
}

// resetWithBackgroundWork runs the resets and checks what is left after them.
func resetWithBackgroundWork(t *testing.T, app *App, eb *awseb.Client, sink *hangingSink, base int) error {
	t.Helper()

	var lastReset time.Time

	for round := range workerResets {
		since := time.Now()

		if err := putAPIDestinationEvents(t.Context(), eb, sink.srv.URL, workerEventsRound); err != nil {
			return fmt.Errorf("round %d: %w", round, err)
		}

		if !sink.waitArrival(since, workerSettle) {
			return fmt.Errorf("round %d: no delivery reached the endpoint", round)
		}

		if _, err := app.Rebuild(); err != nil {
			return fmt.Errorf("round %d: reset: %w", round, err)
		}

		lastReset = time.Now()
	}

	if got := waitGoroutines(base+workerSlack, workerSettle); got > base+workerSlack {
		return fmt.Errorf("%d goroutines %v after %d resets, want at most %d (baseline %d)",
			got, workerSettle, workerResets, base+workerSlack, base)
	}

	if n := sink.arrivedAfter(lastReset.Add(workerSinkGrace)); n > 0 {
		return fmt.Errorf("%d deliveries reached the endpoint after the last reset", n)
	}

	return nil
}

// waitGoroutines waits up to limit for the goroutine count to drop to want
// and returns the last count.
func waitGoroutines(want int, limit time.Duration) int {
	deadline := time.Now().Add(limit)

	for {
		got := runtime.NumGoroutine()
		if got <= want || time.Now().After(deadline) {
			return got
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// putAPIDestinationEvents points an API destination at url and puts n events
// that its rule matches.
func putAPIDestinationEvents(ctx context.Context, eb *awseb.Client, url string, n int) error {
	conn, err := eb.CreateConnection(ctx, &awseb.CreateConnectionInput{
		Name: aws.String("c"), AuthorizationType: ebtypes.ConnectionAuthorizationTypeApiKey,
		AuthParameters: &ebtypes.CreateConnectionAuthRequestParameters{
			ApiKeyAuthParameters: &ebtypes.CreateConnectionApiKeyAuthRequestParameters{
				ApiKeyName: aws.String("k"), ApiKeyValue: aws.String("v"),
			},
		},
	})
	if err != nil {
		return fmt.Errorf("CreateConnection: %w", err)
	}

	dest, err := eb.CreateApiDestination(ctx, &awseb.CreateApiDestinationInput{
		Name: aws.String("d"), ConnectionArn: conn.ConnectionArn,
		InvocationEndpoint: aws.String(url), HttpMethod: ebtypes.ApiDestinationHttpMethodPost,
	})
	if err != nil {
		return fmt.Errorf("CreateApiDestination: %w", err)
	}

	if _, err := eb.PutRule(ctx, &awseb.PutRuleInput{Name: aws.String("r"), EventPattern: aws.String(`{"source":["w"]}`)}); err != nil {
		return fmt.Errorf("PutRule: %w", err)
	}

	if _, err := eb.PutTargets(ctx, &awseb.PutTargetsInput{
		Rule: aws.String("r"), Targets: []ebtypes.Target{{Id: aws.String("d"), Arn: dest.ApiDestinationArn}},
	}); err != nil {
		return fmt.Errorf("PutTargets: %w", err)
	}

	const perCall = 10

	entries := make([]ebtypes.PutEventsRequestEntry, perCall)
	for i := range entries {
		entries[i] = ebtypes.PutEventsRequestEntry{Source: aws.String("w"), DetailType: aws.String("t"), Detail: aws.String(`{}`)}
	}

	for range n / perCall {
		if _, err := eb.PutEvents(ctx, &awseb.PutEventsInput{Entries: entries}); err != nil {
			return fmt.Errorf("PutEvents: %w", err)
		}
	}

	return nil
}

// hangingSink is an endpoint that holds every call until the caller gives up
// or the test ends, and records when each call arrived.
type hangingSink struct {
	srv  *httptest.Server
	done chan struct{}

	mu       sync.Mutex
	arrivals []time.Time
}

func newHangingSink(t *testing.T) *hangingSink {
	t.Helper()

	s := &hangingSink{done: make(chan struct{})}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)

		s.mu.Lock()
		s.arrivals = append(s.arrivals, time.Now())
		s.mu.Unlock()

		select {
		case <-r.Context().Done():
		case <-s.done:
			w.WriteHeader(http.StatusOK)
		}
	}))

	t.Cleanup(func() {
		close(s.done)
		s.srv.Close()
	})

	return s
}

func (s *hangingSink) waitArrival(since time.Time, limit time.Duration) bool {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if s.arrivedAfter(since) > 0 {
			return true
		}
	}

	return false
}

func (s *hangingSink) arrivedAfter(at time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := 0

	for _, a := range s.arrivals {
		if a.After(at) {
			n++
		}
	}

	return n
}
