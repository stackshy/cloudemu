package eventgrid

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/outbound/outboundtest"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// webhookReceiver is a tiny live HTTP server standing in for a subscriber's
// WebHook endpoint, recording every delivered batch.
type webhookReceiver struct {
	*httptest.Server

	mu    sync.Mutex
	calls [][]deliveryEvent
}

func newWebhookReceiver(t *testing.T) *webhookReceiver {
	t.Helper()

	wh := &webhookReceiver{}
	wh.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch []deliveryEvent
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		wh.mu.Lock()
		wh.calls = append(wh.calls, batch)
		wh.mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(wh.Close)

	return wh
}

func (wh *webhookReceiver) events() []deliveryEvent {
	wh.mu.Lock()
	defer wh.mu.Unlock()

	var out []deliveryEvent
	for _, batch := range wh.calls {
		out = append(out, batch...)
	}

	return out
}

// wait returns the events delivered so far once there are n. Deliveries run after
// the publish returned.
func (wh *webhookReceiver) wait(t *testing.T, n int) []deliveryEvent {
	t.Helper()

	require.Eventually(t, func() bool { return len(wh.events()) >= n }, 5*time.Second, 5*time.Millisecond)

	return wh.events()
}

func destinationJSON(endpointURL string) string {
	b, _ := json.Marshal(map[string]any{
		"destination": map[string]any{
			"endpointType": endpointTypeWebHook,
			"properties":   map[string]any{"endpointUrl": endpointURL},
		},
	})

	return string(b)
}

// TestPutEventsDeliversToWebHook is the BLOCKER regression: PutEvents must
// actually reach a subscription's WebHook destination, not just record the
// event in history.
func TestPutEventsDeliversToWebHook(t *testing.T) {
	receiver := newWebhookReceiver(t)

	m, _ := newTestMock()
	ctx := context.Background()

	createTestTopic(t, m, "orders")

	_, err := m.PutRule(ctx, &driver.RuleConfig{
		Name:        "sub1",
		EventBus:    "orders",
		Description: destinationJSON(receiver.URL),
	})
	require.NoError(t, err)

	_, err = m.PutEvents(ctx, []driver.Event{{
		EventBus:   "orders",
		DetailType: "Order.Created",
		Detail:     `{"total":42}`,
		Subject:    "orders/1",
	}})
	require.NoError(t, err)

	got := receiver.wait(t, 1)
	require.Len(t, got, 1)
	assert.Equal(t, "Order.Created", got[0].EventType)
	assert.Equal(t, "orders/1", got[0].Subject)
	assert.JSONEq(t, `{"total":42}`, string(got[0].Data))
}

// TestPutEventsDeliveryHonorsFilter locks the MEDIUM fix: a subscription
// filter that doesn't match the event must suppress delivery, not just
// suppress the MatchedRules count.
func TestPutEventsDeliveryHonorsFilter(t *testing.T) {
	receiver := newWebhookReceiver(t)

	m, _ := newTestMock()
	ctx := context.Background()

	createTestTopic(t, m, "orders")

	props, _ := json.Marshal(map[string]any{
		"destination": map[string]any{
			"endpointType": endpointTypeWebHook,
			"properties":   map[string]any{"endpointUrl": receiver.URL},
		},
		"filter": map[string]any{"subjectBeginsWith": "orders/"},
	})

	_, err := m.PutRule(ctx, &driver.RuleConfig{
		Name:        "sub1",
		EventBus:    "orders",
		Description: string(props),
	})
	require.NoError(t, err)

	_, err = m.PutEvents(ctx, []driver.Event{{
		EventBus:   "orders",
		DetailType: "Invoice.Created",
		Subject:    "invoices/1",
	}})
	require.NoError(t, err)

	time.Sleep(100 * time.Millisecond) // a delivery would arrive after PutEvents returned

	assert.Empty(t, receiver.events(), "non-matching subject must not be delivered")
}

// TestPutEventsWebHookRecursionBounded locks the HIGH fix: a WebHook
// subscription whose endpoint re-publishes to the same topic is a
// self-referential loop, which without a cap never ends. The re-entrant depth guard (carried
// across the webhook round-trip via recursionguard.DepthHeader) must bound the
// chain to MaxDepth deliveries.
func TestPutEventsWebHookRecursionBounded(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	createTestTopic(t, m, "loop")

	var deliveries atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deliveries.Add(1)

		// Seed the depth from the header exactly as the real PublishHandler
		// does, then re-publish to the same topic to close the loop.
		reCtx := context.Background()
		if d, err := strconv.Atoi(r.Header.Get(recursionguard.DepthHeader)); err == nil && d > 0 {
			reCtx = recursionguard.WithDepth(reCtx, d)
		}

		_, _ = m.PutEvents(reCtx, []driver.Event{{
			EventBus:   "loop",
			DetailType: "Loop.Tick",
			Subject:    "loop/1",
		}})

		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	_, err := m.PutRule(ctx, &driver.RuleConfig{
		Name:        "sub-loop",
		EventBus:    "loop",
		Description: destinationJSON(srv.URL),
	})
	require.NoError(t, err)

	_, err = m.PutEvents(ctx, []driver.Event{{
		EventBus:   "loop",
		DetailType: "Loop.Start",
		Subject:    "loop/0",
	}})
	require.NoError(t, err)

	require.Eventually(t, func() bool { return deliveries.Load() >= int32(recursionguard.MaxDepth) }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond) // one more round would arrive by now

	assert.Equal(t, int32(recursionguard.MaxDepth), deliveries.Load(),
		"the self-referential webhook chain must be bounded by the depth cap")
}

// TestMatchedRulesScopedToOwnTopic locks the isolation fix: a subscription on
// one topic must never match an event published to a different topic.
func TestMatchedRulesScopedToOwnTopic(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	createTestTopic(t, m, "topic-a")
	createTestTopic(t, m, "topic-b")

	_, err := m.PutRule(ctx, &driver.RuleConfig{Name: "rule-a", EventBus: "topic-a"})
	require.NoError(t, err)

	event := &driver.Event{
		Source:     "svc",
		DetailType: "Thing",
		EventBus:   "topic-b",
	}

	matched := m.MatchedRules(event)
	assert.Empty(t, matched, "a rule on topic-a must not match an event published to topic-b")
}

// TestPublishInBackgroundStopsOnClose: a background publish returns at once
// and delivers on the provider's pool; closing the provider, as a reset or
// shutdown does, cancels a delivery in flight, and nothing is delivered or
// queued afterwards.
func TestPublishInBackgroundStopsOnClose(t *testing.T) {
	var calls atomic.Int32

	done := make(chan struct{})
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

	m, _ := newTestMock()
	createTestTopic(t, m, "orders")

	_, err := m.PutRule(context.Background(), &driver.RuleConfig{Name: "sub1", EventBus: "orders", Description: destinationJSON(hook.URL)})
	require.NoError(t, err)

	events := []driver.Event{{EventBus: "orders", DetailType: "Order.Created", Detail: `{}`}}

	for range maxDeliveries + 20 {
		m.PublishInBackground(context.Background(), events)
	}

	require.Eventually(t, func() bool { return calls.Load() == maxDeliveries }, 5*time.Second, 5*time.Millisecond)

	closed := make(chan struct{})

	go func() {
		_ = m.Close()

		close(closed)
	}()

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return: a delivery outlived it")
	}

	got := calls.Load()
	m.PublishInBackground(context.Background(), events)
	time.Sleep(100 * time.Millisecond)

	assert.Equal(t, got, calls.Load(), "no delivery after Close")
}

// TestDeliveryDoesNotBlockPublish: PutEvents returns while the webhook hangs,
// and a restore and a close both end the deliveries of the state they replace.
func TestDeliveryDoesNotBlockPublish(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	hook := outboundtest.Hang(t)

	createTestTopic(t, m, "orders")

	_, err := m.PutRule(ctx, &driver.RuleConfig{Name: "sub1", EventBus: "orders", Description: destinationJSON(hook.URL)})
	require.NoError(t, err)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	publish := func() {
		_, err := m.PutEvents(ctx, orderEvents(maxDeliveries+20))
		require.NoError(t, err)
	}

	outboundtest.CheckQueued(t, hook, maxDeliveries, publish, func() error { return m.Restore(ctx, seg) })
	outboundtest.CheckQueued(t, hook, maxDeliveries, publish, m.Close)
}

// TestDeliveryFullQueueCountsDrops: an event the full queue does not take
// counts as DroppedEventCount of its topic.
func TestDeliveryFullQueueCountsDrops(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	m.deliveries = lifecycle.NewPool(m.opts, "test", 1, 1)
	mon := &fakeMonitoring{}
	m.SetMonitoring(mon)

	hook := outboundtest.Hang(t)
	t.Cleanup(func() { _ = m.Close() })
	createTestTopic(t, m, "orders")

	_, err := m.PutRule(ctx, &driver.RuleConfig{Name: "sub1", EventBus: "orders", Description: destinationJSON(hook.URL)})
	require.NoError(t, err)

	res, err := m.PutEvents(ctx, orderEvents(5))
	require.NoError(t, err)
	assert.Equal(t, 5, res.SuccessCount, "a dropped delivery does not fail the publish")

	dropped := 0

	for i := range mon.data {
		if mon.data[i].MetricName == "DroppedEventCount" {
			assert.Equal(t, "orders", mon.data[i].Dimensions["topicName"])

			dropped++
		}
	}

	assert.Equal(t, 3, dropped, "one delivery runs and one is queued")
}

func orderEvents(n int) []driver.Event {
	events := make([]driver.Event, n)
	for i := range events {
		events[i] = driver.Event{EventBus: "orders", DetailType: "Order.Created", Detail: `{}`}
	}

	return events
}
