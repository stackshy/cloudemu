package sns_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	snsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sns"
	sndriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// hungServer accepts requests and never answers until the test ends or the
// request's own context is canceled.
func hungServer(t *testing.T) (*httptest.Server, *atomic.Int32, <-chan struct{}) {
	t.Helper()

	var hits atomic.Int32

	canceled := make(chan struct{}, 64)
	release := make(chan struct{})

	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		hits.Add(1)

		// The server only notices a closed client once the body is consumed.
		_, _ = io.Copy(io.Discard, r.Body)

		select {
		case <-r.Context().Done():
			canceled <- struct{}{}
		case <-release:
		}
	}))

	t.Cleanup(func() { close(release); ts.Close() })

	return ts, &hits, canceled
}

// subscribeConfirmed subscribes endpoint and confirms it with the token the
// Subscribe result carries (what the endpoint would have been mailed).
func subscribeConfirmed(t *testing.T, m *snsprovider.Mock, topic, endpoint string) {
	t.Helper()

	ctx := context.Background()

	sub, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic, Protocol: "http", Endpoint: endpoint})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if _, err := m.ConfirmSubscription(ctx, topic, sub.ConfirmationToken); err != nil {
		t.Fatalf("ConfirmSubscription: %v", err)
	}
}

func TestHungSubscribersDoNotDelayHealthyEndpoint(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)

	hung1, _, _ := hungServer(t)
	hung2, _, _ := hungServer(t)
	healthy, ch := newReceiver(t)

	subscribeConfirmed(t, m, topic.Name, hung1.URL)
	subscribeConfirmed(t, m, topic.Name, hung2.URL)
	subscribeConfirmed(t, m, topic.Name, healthy.URL)

	if decode(t, next(t, ch))["Type"] != "SubscriptionConfirmation" { // sent once on Subscribe
		t.Fatal("expected the healthy endpoint's SubscriptionConfirmation first")
	}

	start := time.Now()

	if _, err := m.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "m"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	r := next(t, ch)
	if decode(t, r)["Type"] != "Notification" {
		t.Fatalf("unexpected message: %s", r.body)
	}

	if d := time.Since(start); d > time.Second {
		t.Fatalf("healthy endpoint delayed %v by hung subscribers", d)
	}
}

func TestCloseCancelsInFlightAndRetries(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)

	hung, hits, canceled := hungServer(t)

	if _, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: hung.URL}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	deadline := time.Now().Add(receiveWait)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("in-flight POST was not canceled by Close")
	}

	// A later publish after Close must not POST anything.
	before := hits.Load()

	_, _ = m.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "late"})

	time.Sleep(300 * time.Millisecond)

	if hits.Load() != before {
		t.Fatal("a POST was made after Close")
	}
}

func TestRestoreCancelsPendingRetries(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)
	ts, ch := newReceiver(t, 503, 503, 503)

	if _, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	next(t, ch) // first attempt failed; a retry is scheduled

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if err := m.Restore(ctx, snapshot.Segment{State: json.RawMessage(snap.State)}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	expectNone(t, ch)
}

func TestBurstKeepsGoroutinesBounded(t *testing.T) {
	ctx := context.Background()
	m := snsprovider.New(config.NewOptions())

	topic, _ := m.CreateTopic(ctx, sndriver.TopicConfig{Name: "burst"})
	hung, _, _ := hungServer(t)

	subscribeConfirmed(t, m, topic.Name, hung.URL)

	base := runtime.NumGoroutine()

	for i := 0; i < 5000; i++ {
		if _, err := m.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "x"}); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}

	time.Sleep(200 * time.Millisecond)

	if delta := runtime.NumGoroutine() - base; delta > 60 {
		t.Fatalf("goroutines grew by %d under a burst", delta)
	}

	_ = m.Close()
}

func TestResubscribePendingResendsConfirmation(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)
	ts, ch := newReceiver(t)

	cfg := sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL}

	first, err := m.Subscribe(ctx, cfg)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	next(t, ch)

	second, err := m.Subscribe(ctx, cfg)
	if err != nil || second.ID != first.ID {
		t.Fatalf("re-Subscribe: %v %+v", err, second)
	}

	if got := decode(t, next(t, ch)); got["Type"] != "SubscriptionConfirmation" || got["Token"] != first.ConfirmationToken {
		t.Fatalf("confirmation not resent with the same token: %v", got)
	}
}

// TestBacklogToHungEndpointDoesNotStarveOthers: many queued deliveries to one
// hung subscriber hold at most its per-endpoint slots, so a healthy topic's
// notification still arrives promptly.
func TestBacklogToHungEndpointDoesNotStarveOthers(t *testing.T) {
	ctx := context.Background()
	m, hungTopic := newHTTPEnv(t)

	hung, _, _ := hungServer(t)
	subscribeConfirmed(t, m, hungTopic.Name, hung.URL)

	for range 60 {
		if _, err := m.Publish(ctx, sndriver.PublishInput{TopicID: hungTopic.Name, Message: "m"}); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}

	healthyTopic, err := m.CreateTopic(ctx, sndriver.TopicConfig{Name: "healthy"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	healthy, ch := newReceiver(t)
	subscribeConfirmed(t, m, healthyTopic.Name, healthy.URL)
	next(t, ch) // its SubscriptionConfirmation

	start := time.Now()

	if _, err := m.Publish(ctx, sndriver.PublishInput{TopicID: healthyTopic.Name, Message: "m"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	if r := next(t, ch); decode(t, r)["Type"] != "Notification" {
		t.Fatalf("unexpected message: %s", r.body)
	}

	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("healthy topic delayed %v behind a hung subscriber's backlog", d)
	}
}
