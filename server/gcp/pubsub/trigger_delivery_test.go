package pubsub_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	pubsubprov "github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"
	pubsubsrv "github.com/stackshy/cloudemu/v2/server/gcp/pubsub"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// fakeTrigger records the attempts it receives. It rejects every message
// unless accept says otherwise, and with block it waits until the delivery is
// canceled.
type fakeTrigger struct {
	mu     sync.Mutex
	depths []int
	routed []bool
	accept func(attempt int) bool
	block  bool
}

func (f *fakeTrigger) DeliverPubSub(ctx context.Context, _, _, _ string, _ []byte, routed bool) bool {
	f.mu.Lock()
	n := len(f.depths)
	f.depths = append(f.depths, recursionguard.Depth(ctx))
	f.routed = append(f.routed, routed)
	block := f.block
	f.mu.Unlock()

	if block {
		<-ctx.Done()
		return false
	}

	return f.accept != nil && f.accept(n)
}

func (f *fakeTrigger) attempts() []int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]int(nil), f.depths...)
}

func (f *fakeTrigger) routedFlags() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]bool(nil), f.routed...)
}

// triggerEnv is a Pub/Sub handler with one Eventarc-managed topic and
// subscription delivering to a fakeTrigger.
type triggerEnv struct {
	ps    *pubsubprov.API
	h     *pubsubsrv.Handler
	srv   *httptest.Server
	fake  *fakeTrigger
	topic string
	sub   string
}

func newTriggerEnv(t *testing.T, fake *fakeTrigger) *triggerEnv {
	t.Helper()

	ctx := context.Background()
	ps := cloudemu.NewGCP(config.WithGCPProjects(project, "p")).PubSub
	h := pubsubsrv.New(ps, project)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { _ = ps.Close() })

	ps.SetTriggerDeliverer(fake)

	e := &triggerEnv{
		ps: ps, h: h, srv: srv, fake: fake,
		topic: "projects/" + project + "/topics/trig", sub: "projects/" + project + "/subscriptions/trig-sub",
	}

	if err := h.CreateManagedTopic(ctx, e.topic); err != nil {
		t.Fatal(err)
	}

	if err := h.CreateManagedSubscription(ctx, e.sub, e.topic, "projects/p/locations/l/triggers/t"); err != nil {
		t.Fatal(err)
	}

	return e
}

func (e *triggerEnv) publish(t *testing.T, body string) {
	t.Helper()

	resp := doRequest(t, e.srv, http.MethodPost, topicURL("trig")+":publish", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish = %d: %s", resp.StatusCode, readBody(t, resp))
	}

	_ = readBody(t, resp)
}

// waitIdle waits until the goroutine count drops back to at most base.
func waitIdle(t *testing.T, base int) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > base {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines = %d, want at most %d", runtime.NumGoroutine(), base)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// TestTriggerDeliveryStopsOnClose: closing the provider (what serve does to
// the state a reset or restore replaces) drops the queued deliveries, cancels the
// ones in flight and leaves no worker running.
func TestTriggerDeliveryStopsOnClose(t *testing.T) {
	fake := &fakeTrigger{block: true}
	e := newTriggerEnv(t, fake)

	// Open the keep-alive connection the publishes reuse before counting.
	_ = readBody(t, doRequest(t, e.srv, http.MethodGet, topicURL("trig"), ""))
	base := runtime.NumGoroutine()

	for range 50 {
		e.publish(t, `{"messages":[{"data":"aGk="}]}`)
	}

	waitAttempts(t, fake, 4)

	if err := e.ps.Close(); err != nil {
		t.Fatal(err)
	}

	waitIdle(t, base)

	got := len(fake.attempts())
	e.ps.Tick(context.Background(), time.Now().Add(time.Hour))
	time.Sleep(50 * time.Millisecond)

	if n := len(fake.attempts()); n != got {
		t.Fatalf("attempts after close = %d, want %d", n, got)
	}
}

// TestTriggerDeliveryDroppedOnRestore: replacing the state drops the old
// state's queued deliveries, and the pool keeps delivering for the new state.
func TestTriggerDeliveryDroppedOnRestore(t *testing.T) {
	fake := &fakeTrigger{accept: func(int) bool { return true }}
	e := newTriggerEnv(t, fake)

	saved, err := snapshottest.Take(context.Background(), e.ps, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fake.mu.Lock()
	fake.block = true
	fake.mu.Unlock()

	for range 50 {
		e.publish(t, `{"messages":[{"data":"aGk="}]}`)
	}

	waitAttempts(t, fake, 4)

	if err := e.ps.Restore(context.Background(), saved); err != nil {
		t.Fatal(err)
	}

	time.Sleep(100 * time.Millisecond)

	if n := len(fake.attempts()); n != 4 {
		t.Fatalf("attempts after restore = %d, want the 4 in flight", n)
	}

	fake.mu.Lock()
	fake.block = false
	fake.mu.Unlock()

	e.publish(t, `{"messages":[{"data":"aGk="}]}`)
	waitAttempts(t, fake, 5)
}

// TestTriggerMessageRoutedFlag: a publisher's message is never taken for an
// event Eventarc routed, whatever its attributes; only PublishEvent sets it.
func TestTriggerMessageRoutedFlag(t *testing.T) {
	fake := &fakeTrigger{accept: func(int) bool { return true }}
	e := newTriggerEnv(t, fake)

	e.publish(t, `{"messages":[{"data":"aGk=","attributes":{"ce-type":"com.example.created","ce-id":"1"}}]}`)
	waitAttempts(t, fake, 1)

	e.ps.PublishEvent(context.Background(), project, "trig",
		&mqdriver.PubSubMessage{Data: "{}", Attributes: map[string]string{"ce-type": "x"}, Routed: true})
	waitAttempts(t, fake, 2)

	if got := fake.routedFlags(); !reflect.DeepEqual(got, []bool{false, true}) {
		t.Fatalf("routed flags = %v, want [false true]", got)
	}
}

// TestTriggerRetryWithoutTick: a failed delivery is retried by the provider's
// own timer, so the Go library and serve --tick-interval 0 retry too.
func TestTriggerRetryWithoutTick(t *testing.T) {
	fake := &fakeTrigger{accept: func(n int) bool { return n > 0 }}
	e := newTriggerEnv(t, fake)

	patch := doRequest(t, e.srv, http.MethodPatch, subURL("trig-sub"),
		`{"subscription":{"retryPolicy":{"minimumBackoff":"0s","maximumBackoff":"1s"}},"updateMask":"retryPolicy"}`)
	if patch.StatusCode != http.StatusOK {
		t.Fatalf("patch = %d: %s", patch.StatusCode, readBody(t, patch))
	}

	e.publish(t, `{"messages":[{"data":"aGk="}]}`)
	waitAttempts(t, fake, 2)
}

func waitAttempts(t *testing.T, f *fakeTrigger, n int) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for len(f.attempts()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("attempts = %d, want %d", len(f.attempts()), n)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// TestTriggerSubscriptionRetriesThenDeadLetters: a trigger subscription keeps
// a rejected message, retries it on Tick after its backoff, forwards it to the
// dead letter topic once the attempts are spent, and carries the publisher's
// delivery depth to the trigger.
func TestTriggerSubscriptionRetriesThenDeadLetters(t *testing.T) {
	ctx := context.Background()
	ps := cloudemu.NewGCP(config.WithGCPProjects(project, "p")).PubSub
	t.Cleanup(func() { _ = ps.Close() })

	h := pubsubsrv.New(ps, project)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	fake := &fakeTrigger{}
	ps.SetTriggerDeliverer(fake)

	topic := "projects/" + project + "/topics/trig"
	sub := "projects/" + project + "/subscriptions/trig-sub"

	if err := h.CreateManagedTopic(ctx, topic); err != nil {
		t.Fatal(err)
	}

	if err := h.CreateManagedSubscription(ctx, sub, topic, "projects/p/locations/l/triggers/t"); err != nil {
		t.Fatal(err)
	}

	doRequest(t, srv, http.MethodPut, topicURL("dlq"), `{}`)
	doRequest(t, srv, http.MethodPut, subURL("dlq-pull"), `{"topic":"projects/`+project+`/topics/dlq"}`)

	patch := doRequest(t, srv, http.MethodPatch, subURL("trig-sub"),
		`{"subscription":{"deadLetterPolicy":{"deadLetterTopic":"projects/`+project+`/topics/dlq","maxDeliveryAttempts":5}},`+
			`"updateMask":"deadLetterPolicy"}`)
	if patch.StatusCode != http.StatusOK {
		t.Fatalf("patch = %d: %s", patch.StatusCode, readBody(t, patch))
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+topicURL("trig")+":publish",
		strings.NewReader(`{"messages":[{"data":"aGk="}]}`))
	req.Header.Set(recursionguard.DepthHeader, "3")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	waitAttempts(t, fake, 1)

	if d := fake.attempts()[0]; d != 3 {
		t.Fatalf("delivery depth = %d, want 3", d)
	}

	for n := 2; n <= 5; n++ {
		ps.Tick(context.Background(), time.Now().Add(time.Duration(n)*time.Hour))
		waitAttempts(t, fake, n)
	}

	pull := doRequest(t, srv, http.MethodPost, subURL("dlq-pull")+":pull", `{"maxMessages":10}`)

	var pr struct {
		ReceivedMessages []struct {
			Message struct {
				Attributes map[string]string `json:"attributes"`
			} `json:"message"`
		} `json:"receivedMessages"`
	}

	if err := json.Unmarshal([]byte(readBody(t, pull)), &pr); err != nil || len(pr.ReceivedMessages) != 1 {
		t.Fatalf("dead letter pull = %+v, %v", pr, err)
	}

	if got := pr.ReceivedMessages[0].Message.Attributes["CloudPubSubDeadLetterSourceDeliveryCount"]; got != "5" {
		t.Fatalf("delivery count = %q, want 5", got)
	}

	ps.Tick(context.Background(), time.Now().Add(100*time.Hour))
	time.Sleep(50 * time.Millisecond)

	if n := len(fake.attempts()); n != 5 {
		t.Fatalf("attempts after dead lettering = %d, want 5", n)
	}

	h.DeleteManagedSubscription(ctx, sub)
	h.DeleteManagedTopic(ctx, topic)

	if h.CheckTopic(ctx, topic) == nil {
		t.Fatal("managed topic still exists")
	}
}
