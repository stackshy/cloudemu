package sns

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// TestFreedSlotGoesToParkedDelivery: when an endpoint's POST finishes while a
// delivery is parked for it, the slot passes to that delivery, so a newer
// delivery arriving in between is parked behind it instead of overtaking.
func TestFreedSlotGoesToParkedDelivery(t *testing.T) {
	disp := newDispatcher()

	const ep = "http://subscriber"

	for range httpPerEndpoint {
		if ok, _ := disp.acquire(&httpDelivery{endpoint: ep}); !ok {
			t.Fatal("expected a free slot")
		}
	}

	old := &httpDelivery{endpoint: ep, msgID: "old"}
	if ok, parked := disp.acquire(old); ok || !parked {
		t.Fatalf("saturated endpoint: acquire = %v, parked = %v", ok, parked)
	}

	next := disp.release(ep)
	if next != old || !next.slotHeld {
		t.Fatalf("release handed off %+v, want the parked delivery holding the slot", next)
	}

	newer := &httpDelivery{endpoint: ep, msgID: "new"}
	if ok, parked := disp.acquire(newer); ok || !parked {
		t.Fatalf("newer delivery overtook the parked one: acquire = %v, parked = %v", ok, parked)
	}

	if got := disp.inflight[ep]; got != httpPerEndpoint {
		t.Fatalf("inflight = %d, want %d", got, httpPerEndpoint)
	}
}

// TestUnusedHandedOffSlotIsFreed: a handed-off slot that is never used gives the
// capacity back.
func TestUnusedHandedOffSlotIsFreed(t *testing.T) {
	disp := newDispatcher()

	const ep = "http://subscriber"

	disp.acquire(&httpDelivery{endpoint: ep})
	disp.freeSlot(ep)

	if _, ok := disp.inflight[ep]; ok {
		t.Fatalf("inflight entry left behind: %v", disp.inflight)
	}
}

// deliveryMetrics records the delivery outcomes SNS reports.
type deliveryMetrics struct {
	mondriver.Monitoring

	mu    sync.Mutex
	names []string
}

func (r *deliveryMetrics) PutMetricData(_ context.Context, data []mondriver.MetricDatum) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, d := range data {
		if d.MetricName == metricNotificationsDelivered || d.MetricName == metricNotificationsFailed {
			r.names = append(r.names, d.MetricName)
		}
	}

	return nil
}

func (r *deliveryMetrics) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.names)
}

// blockedSubscriber is a mock with one confirmed http subscription to an
// endpoint that holds every call until release or its caller gives up. entered
// gets one value per call, up to 100.
func blockedSubscriber(t *testing.T) (m *Mock, metrics *deliveryMetrics, entered <-chan struct{}, release func()) {
	t.Helper()

	calls, hold := make(chan struct{}, 100), make(chan struct{})
	release = sync.OnceFunc(func() { close(hold) })

	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case calls <- struct{}{}:
		default:
		}

		select {
		case <-hold:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { release(); srv.Close() })

	m, metrics = New(config.NewOptions()), &deliveryMetrics{}
	m.SetMonitoring(metrics)
	t.Cleanup(func() { _ = m.Close() })

	ctx := context.Background()
	if _, err := m.CreateTopic(ctx, sndriver.TopicConfig{Name: "t"}); err != nil {
		t.Fatal(err)
	}

	sub, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: "t", Protocol: protocolHTTP, Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.ConfirmSubscription(ctx, "t", sub.ConfirmationToken); err != nil {
		t.Fatal(err)
	}

	<-calls // the SubscriptionConfirmation, still held

	return m, metrics, calls, release
}

func publishN(t *testing.T, m *Mock, n int) {
	t.Helper()

	for range n {
		if _, err := m.Publish(context.Background(), sndriver.PublishInput{TopicID: "t", Message: "m"}); err != nil {
			t.Fatal(err)
		}
	}
}

// waitOutcomes waits for the recorded outcomes to be want.
func waitOutcomes(t *testing.T, metrics *deliveryMetrics, want ...string) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); !slices.Equal(metrics.list(), want); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("delivery metrics = %v, want %v", metrics.list(), want)
		}
	}
}

// TestFullQueueCountsFailedNotifications: a delivery that finds the queue full
// is dropped and counts as NumberOfNotificationsFailed; the ones in the queue
// are delivered.
func TestFullQueueCountsFailedNotifications(t *testing.T) {
	m, metrics, entered, release := blockedSubscriber(t)

	m.disp.pool = lifecycle.NewPool(m.opts, "test", 1, 1)

	publishN(t, m, 1)
	<-entered
	publishN(t, m, 2) // one waits in the queue, one finds it full

	waitOutcomes(t, metrics, metricNotificationsFailed)
	release()
	waitOutcomes(t, metrics, metricNotificationsFailed, metricNotificationsDelivered, metricNotificationsDelivered)
}

// TestRestoreAbandonsDeliveries: a Restore stops the POSTs of the state it
// replaces, which count as neither delivered nor failed in the new one, and
// the restored topic delivers.
func TestRestoreAbandonsDeliveries(t *testing.T) {
	m, metrics, entered, release := blockedSubscriber(t)
	ctx := context.Background()

	state, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	publishN(t, m, 1)
	<-entered
	publishN(t, m, 20) // parked behind the two calls in flight

	if err := m.Restore(ctx, state); err != nil {
		t.Fatal(err)
	}

	if got := metrics.list(); len(got) != 0 {
		t.Fatalf("deliveries of the replaced state count as %v", got)
	}

	if n := len(entered); n != 0 {
		t.Fatalf("%d parked deliveries were sent by the Restore", n)
	}

	release()
	publishN(t, m, 1)
	waitOutcomes(t, metrics, metricNotificationsDelivered)
}

// TestPublishDuringResetKeepsNoSlot: a delivery sent while the state is being
// replaced may be canceled, but leaves no POST slot of the new dispatcher
// taken, which would park every later delivery to its endpoint.
func TestPublishDuringResetKeepsNoSlot(t *testing.T) {
	m, _, _, release := blockedSubscriber(t)
	release()

	var wg sync.WaitGroup

	stop := make(chan struct{})

	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = m.Publish(context.Background(), sndriver.PublishInput{TopicID: "t", Message: "m"})
				}
			}
		})
	}

	for range 50 {
		m.disp.reset()
		time.Sleep(time.Millisecond)
	}

	close(stop)
	wg.Wait()

	disp := m.disp.get()
	idle := func() bool {
		disp.mu.Lock()
		defer disp.mu.Unlock()

		return len(disp.inflight) == 0 && disp.backlogN == 0
	}

	for deadline := time.Now().Add(20 * time.Second); !idle(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("POST slots are still taken after the deliveries ended")
		}
	}
}
