package pubsub

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/outbound/outboundtest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const pushWait = 5 * time.Second

func pushTo(url string) driver.PubSubSubscriptionSettings {
	config, _ := json.Marshal(map[string]string{"pushEndpoint": url})

	return driver.PubSubSubscriptionSettings{Topic: "orders", PushConfig: config}
}

func publishN(t *testing.T, m *Mock, n int, orderingKey string) {
	t.Helper()

	msgs := make([]driver.PubSubMessage, n)
	for i := range msgs {
		msgs[i] = driver.PubSubMessage{Data: strconv.Itoa(i), OrderingKey: orderingKey}
	}

	_, err := m.PublishMessages(context.Background(), "orders", msgs)
	require.NoError(t, err)
}

// TestPushWorkersStopOnClose: a publish returns while the endpoint hangs, and
// closing the service cancels the open requests, drops the queued ones and
// leaves no goroutine.
func TestPushWorkersStopOnClose(t *testing.T) {
	m, _ := newTestMock()
	endpoint := outboundtest.Hang(t)

	addTopic(t, m, "orders")
	addSub(t, m, "push", pushTo(endpoint.URL))

	base := runtime.NumGoroutine()

	outboundtest.CheckQueued(t, endpoint, pushWorkers, func() { publishN(t, m, 50, "") }, m.Close)

	assert.Eventually(t, func() bool { return runtime.NumGoroutine() <= base+1 }, pushWait, 10*time.Millisecond)

	_, err := m.PublishMessages(context.Background(), "orders", []driver.PubSubMessage{body("late")})
	require.NoError(t, err)
	assert.Len(t, pull(t, m, "push"), 51, "a closed service pushes nothing, so the messages can be pulled")
}

// TestPushWorkersStopOnRestore: a restore drops the pushes of the state it
// replaces, and the messages of the saved state can be pulled.
func TestPushWorkersStopOnRestore(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	t.Cleanup(func() { _ = m.Close() })

	endpoint := outboundtest.Hang(t)

	addTopic(t, m, "orders")
	addSub(t, m, "push", pushTo(endpoint.URL))

	var saved snapshot.Segment

	outboundtest.CheckQueued(t, endpoint, pushWorkers, func() { publishN(t, m, 40, "") }, func() (err error) {
		if saved, err = snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
			return err
		}

		return m.Restore(ctx, saved)
	})

	assert.Len(t, pull(t, m, "push"), 40)
	assert.Empty(t, m.deliveries.lines)
}

type pushMetrics struct {
	mondriver.Monitoring

	mu     sync.Mutex
	counts map[string]int
}

func (p *pushMetrics) PutMetricData(_ context.Context, data []mondriver.MetricDatum) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	for i := range data {
		if data[i].MetricName == "subscription/push_request_count" {
			p.counts[data[i].Dimensions["response_class"]+" "+data[i].Dimensions["response_code"]]++
		}
	}

	return nil
}

func (p *pushMetrics) all() map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return maps.Clone(p.counts)
}

// TestPushFullQueueCountsDrops: messages the full queue does not take count as
// failed push requests and can be pulled. An ordered line counts as a whole.
func TestPushFullQueueCountsDrops(t *testing.T) {
	m, _ := newTestMock()
	m.deliveries.pool = lifecycle.NewPool(m.opts, "small", 1, 1)
	t.Cleanup(func() { _ = m.Close() })

	metrics := &pushMetrics{counts: map[string]int{}}
	m.SetMonitoring(metrics)

	endpoint := outboundtest.Hang(t)
	settings := pushTo(endpoint.URL)
	settings.EnableMessageOrdering = true

	addTopic(t, m, "orders")
	addSub(t, m, "push", settings)

	publishN(t, m, 5, "")
	assert.Equal(t, map[string]int{"internal ": 3}, metrics.all())
	assert.Len(t, pull(t, m, "push"), 3)

	publishN(t, m, 1, "key")
	assert.Equal(t, map[string]int{"internal ": 4}, metrics.all())
	assert.Empty(t, m.deliveries.lines)
}

// TestPushResults: a message the endpoint accepts is acknowledged, any other
// can be pulled, and each request counts by its result.
func TestPushResults(t *testing.T) {
	for _, tt := range []struct {
		status int
		count  string
		left   int
	}{
		{status: http.StatusNoContent, count: "ack 204"},
		{status: http.StatusNotModified, count: "invalid 304", left: 1},
		{status: http.StatusNotFound, count: "remote_server_4xx 404", left: 1},
		{status: http.StatusBadGateway, count: "remote_server_5xx 502", left: 1},
		{count: "unreachable ", left: 1},
	} {
		t.Run(tt.count, func(t *testing.T) {
			m, _ := newTestMock()
			t.Cleanup(func() { _ = m.Close() })

			metrics := &pushMetrics{counts: map[string]int{}}
			m.SetMonitoring(metrics)

			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tt.status) }))
			defer endpoint.Close()

			if tt.status == 0 {
				endpoint.Close()
			}

			addTopic(t, m, "orders")
			addSub(t, m, "push", pushTo(endpoint.URL))
			publishN(t, m, 1, "")

			require.Eventually(t, func() bool { return len(metrics.all()) > 0 }, pushWait, time.Millisecond)
			assert.Equal(t, map[string]int{tt.count: 1}, metrics.all())
			assert.Len(t, pull(t, m, "push"), tt.left)
		})
	}
}

// TestPushKeepsOrder: a subscription with message ordering gets the messages of
// a key one after the other, also over two publishes, and only the ones its
// filter lets through.
func TestPushKeepsOrder(t *testing.T) {
	m, _ := newTestMock()
	t.Cleanup(func() { _ = m.Close() })

	var (
		mu  sync.Mutex
		got []string
	)

	endpoint := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var env pushEnvelope

		_ = json.NewDecoder(r.Body).Decode(&env)

		mu.Lock()
		defer mu.Unlock()

		got = append(got, env.Message.MessageID)
	}))
	defer endpoint.Close()

	settings := pushTo(endpoint.URL)
	settings.EnableMessageOrdering, settings.Filter = true, "NOT attributes:skip"

	addTopic(t, m, "orders")
	addSub(t, m, "push", settings)

	_, err := m.PublishMessages(context.Background(), "orders",
		[]driver.PubSubMessage{{Data: "x", OrderingKey: "key", Attributes: map[string]string{"skip": "1"}}})
	require.NoError(t, err)

	publishN(t, m, 20, "key")
	publishN(t, m, 20, "key")

	want := make([]string, 0, 40)
	for id := 2; id <= 41; id++ {
		want = append(want, strconv.Itoa(id))
	}

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()

		return len(got) >= len(want)
	}, pushWait, 5*time.Millisecond)

	assert.Equal(t, want, got)

	// Nobody pulls: the pushed messages and the filtered one leave the log.
	require.Eventually(t, func() bool {
		m.PruneTopicLog(testProject, "orders")

		return len(m.TopicLog(testProject, "orders").Messages) == 0
	}, pushWait, 5*time.Millisecond)
}

type invoker struct{ topics []string }

func (i *invoker) InvokeForTopic(_ context.Context, project, topic string, _ []byte) {
	i.topics = append(i.topics, project+"/"+topic)
}

// TestPublishInvokesFunctions: a client publish and an event of another service
// both reach the functions of the topic.
func TestPublishInvokesFunctions(t *testing.T) {
	m, _ := newTestMock()
	t.Cleanup(func() { _ = m.Close() })

	fn := &invoker{}
	m.SetFunctionInvoker(fn)

	addTopic(t, m, "orders")
	publishN(t, m, 1, "")

	msg := body("event")
	assert.Equal(t, "2", m.PublishEvent(context.Background(), testProject, "orders", &msg).ID)
	assert.Equal(t, []string{testProject + "/orders", testProject + "/orders"}, fn.topics)
}
