//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awseb "github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// shutdownTimeout is the --shutdown-timeout of the backlog row.
const shutdownTimeout = 3 * time.Second

// TestServeWorkers holds the background work rows: serve's own work stops
// when serve stops.
func TestServeWorkers(t *testing.T) {
	runServeRows(t, []serveRow{
		{
			Name: "serve/shutdown-with-backlog", Leg: servetest.LegAWS,
			Opts: []servetest.Option{servetest.WithFlags("--shutdown-timeout", shutdownTimeout.String(), "--latency", "500ms")},
			Run:  serveShutdownWithBacklog,
		},
		{
			Name: "serve/workers-stop-on-reset", Leg: servetest.LegAWS,
			Gap: &servetest.Gap{Issues: []string{"I1"}, Symptom: "reached the sink after reset"},
			Run: serveWorkersStopOnReset,
		},
		{
			Name: "serve/workers-stop-on-repeated-reset", Leg: servetest.LegAWS,
			Gap: &servetest.Gap{Issues: []string{"I1"}, Symptom: "still open at the sink|reached the sink after reset"},
			Run: serveWorkersStopOnRepeatedReset,
		},
	})
}

// backlogRequests is how many slow requests are in flight when serve stops.
const backlogRequests = 32

// serveShutdownWithBacklog is W02: with requests in flight (each held 500 ms
// by --latency), a graceful stop exits 0 within --shutdown-timeout.
func serveShutdownWithBacklog(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	s3c := awsS3(inst)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("w02-bucket")}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	var wg sync.WaitGroup

	for i := range backlogRequests {
		wg.Go(func() {
			_, _ = s3c.PutObject(ctx, &s3.PutObjectInput{
				Bucket: aws.String("w02-bucket"), Key: aws.String(fmt.Sprintf("k%02d", i)), Body: strings.NewReader("v"),
			})
		})
	}

	// Let the requests reach serve before it is told to stop.
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	exit := inst.Stop(servetest.StopGraceful)
	took := time.Since(start)

	wg.Wait()

	if exit.Code != 0 {
		return fmt.Errorf("%w: serve exited %d after SIGTERM with a backlog", errUnexpected, exit.Code)
	}

	// The grace period plus the time a process needs to exit.
	if limit := shutdownTimeout + 2*time.Second; took > limit {
		return fmt.Errorf("%w: serve took %v to exit, want at most %v", errUnexpected, took, limit)
	}

	return nil
}

// Worker row sizes. maxSinkConcurrency is how many API destination calls one
// EventBridge may have open at once.
const (
	workerEvents       = 300
	repeatedResets     = 5
	repeatedEvents     = 100
	eventsPerPut       = 10
	maxSinkConcurrency = 64
	sinkHoldShort      = time.Second
	sinkHoldLong       = 4 * time.Second
	afterResetWait     = 2 * time.Second
	resetGrace         = 250 * time.Millisecond
	firstArrivalWait   = 10 * time.Second
)

// serveWorkersStopOnReset is W01: an EventBridge API destination whose
// endpoint answers after 1 s gets 300 events, then /_cloudemu/reset. No call
// reaches the endpoint after the reset, and the endpoint never sees more
// calls at once than one EventBridge makes.
func serveWorkersStopOnReset(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the API destination endpoint listens on the test's 127.0.0.1")

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldShort)
	eb := awsEventBridge(inst)

	if err := putToAPIDestination(ctx, eb, sink.url(), workerEvents); err != nil {
		return err
	}

	if err := sink.waitArrival(firstArrivalWait); err != nil {
		return err
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	resetAt := time.Now()

	time.Sleep(afterResetWait)

	if n := sink.arrivedAfter(resetAt.Add(resetGrace)); n > 0 {
		return fmt.Errorf("%w: %d deliveries reached the sink after reset", errUnexpected, n)
	}

	return sink.checkPeak()
}

// serveWorkersStopOnRepeatedReset resets five times, each time with 100
// events in flight to an endpoint that holds every call for 4 s. Within 2 s of
// each reset no call is still open at the endpoint, so the work of the old
// state does not pile up, and no call arrives after the last reset.
func serveWorkersStopOnRepeatedReset(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the API destination endpoint listens on the test's 127.0.0.1")

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldLong)
	eb := awsEventBridge(inst)

	var resetAt time.Time

	for round := range repeatedResets {
		since := time.Now()

		if err := putToAPIDestination(ctx, eb, sink.url(), repeatedEvents); err != nil {
			return fmt.Errorf("round %d: %w", round, err)
		}

		if err := sink.waitArrivalSince(since, firstArrivalWait); err != nil {
			return fmt.Errorf("round %d: %w", round, err)
		}

		if err := inst.Admin().Reset(ctx); err != nil {
			return fmt.Errorf("round %d: reset: %w", round, err)
		}

		resetAt = time.Now()

		if open := sink.waitIdle(afterResetWait); open > 0 {
			return fmt.Errorf("%w: round %d: %d deliveries still open at the sink %v after reset",
				errUnexpected, round, open, afterResetWait)
		}
	}

	if n := sink.arrivedAfter(resetAt.Add(resetGrace)); n > 0 {
		return fmt.Errorf("%w: %d deliveries reached the sink after reset", errUnexpected, n)
	}

	return sink.checkPeak()
}

func awsEventBridge(inst *servetest.Instance) *awseb.Client {
	return awseb.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""))
}

// putToAPIDestination creates an API key connection, an API destination for
// url, a rule and its target, then puts n matching events.
func putToAPIDestination(ctx context.Context, eb *awseb.Client, url string, n int) error {
	conn, err := eb.CreateConnection(ctx, &awseb.CreateConnectionInput{
		Name: aws.String("w01"), AuthorizationType: ebtypes.ConnectionAuthorizationTypeApiKey,
		AuthParameters: &ebtypes.CreateConnectionAuthRequestParameters{
			ApiKeyAuthParameters: &ebtypes.CreateConnectionApiKeyAuthRequestParameters{
				ApiKeyName: aws.String("x-api-key"), ApiKeyValue: aws.String("w01"),
			},
		},
	})
	if err != nil {
		return fmt.Errorf("CreateConnection: %w", err)
	}

	dest, err := eb.CreateApiDestination(ctx, &awseb.CreateApiDestinationInput{
		Name: aws.String("w01"), ConnectionArn: conn.ConnectionArn,
		InvocationEndpoint: aws.String(url), HttpMethod: ebtypes.ApiDestinationHttpMethodPost,
	})
	if err != nil {
		return fmt.Errorf("CreateApiDestination: %w", err)
	}

	if _, err := eb.PutRule(ctx, &awseb.PutRuleInput{Name: aws.String("w01"), EventPattern: aws.String(`{"source":["w01"]}`)}); err != nil {
		return fmt.Errorf("PutRule: %w", err)
	}

	if _, err := eb.PutTargets(ctx, &awseb.PutTargetsInput{
		Rule: aws.String("w01"), Targets: []ebtypes.Target{{Id: aws.String("d"), Arn: dest.ApiDestinationArn}},
	}); err != nil {
		return fmt.Errorf("PutTargets: %w", err)
	}

	entries := make([]ebtypes.PutEventsRequestEntry, eventsPerPut)
	for i := range entries {
		entries[i] = ebtypes.PutEventsRequestEntry{Source: aws.String("w01"), DetailType: aws.String("t"), Detail: aws.String(`{}`)}
	}

	for range n / eventsPerPut {
		if _, err := eb.PutEvents(ctx, &awseb.PutEventsInput{Entries: entries}); err != nil {
			return fmt.Errorf("PutEvents: %w", err)
		}
	}

	return nil
}

// slowSink is an API destination endpoint on 127.0.0.1 that holds every call
// for hold, or until the caller gives up. It records when each call arrived
// and the most calls it had open at once.
type slowSink struct {
	srv  *httptest.Server
	hold time.Duration
	done chan struct{}

	mu       sync.Mutex
	arrivals []time.Time
	open     int
	peak     int
}

func newSlowSink(t *testing.T, hold time.Duration) *slowSink {
	t.Helper()

	s := &slowSink{hold: hold, done: make(chan struct{})}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))

	t.Cleanup(func() {
		close(s.done)
		s.srv.Close()
	})

	return s
}

func (s *slowSink) url() string { return s.srv.URL + "/w01" }

func (s *slowSink) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.arrivals = append(s.arrivals, time.Now())
	s.open++
	s.peak = max(s.peak, s.open)
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.open--
		s.mu.Unlock()
	}()

	select {
	case <-time.After(s.hold):
	case <-r.Context().Done():
		return
	case <-s.done:
	}

	w.WriteHeader(http.StatusOK)
}

func (s *slowSink) waitArrival(limit time.Duration) error {
	return s.waitArrivalSince(time.Time{}, limit)
}

// waitArrivalSince waits until a call arrived after since.
func (s *slowSink) waitArrivalSince(since time.Time, limit time.Duration) error {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s.arrivedAfter(since) > 0 {
			return nil
		}
	}

	return fmt.Errorf("%w: no API destination call reached the sink within %v", errUnexpected, limit)
}

// waitIdle waits up to limit for the sink to have no open call and returns
// how many are still open.
func (s *slowSink) waitIdle(limit time.Duration) int {
	for deadline := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		open := s.open
		s.mu.Unlock()

		if open == 0 || time.Now().After(deadline) {
			return open
		}
	}
}

func (s *slowSink) arrivedAfter(at time.Time) int {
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

func (s *slowSink) checkPeak() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.peak > maxSinkConcurrency {
		return fmt.Errorf("%w: %d API destination calls were open at once, want at most %d", errUnexpected, s.peak, maxSinkConcurrency)
	}

	return nil
}
