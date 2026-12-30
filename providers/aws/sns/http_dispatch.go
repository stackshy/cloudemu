package sns

import (
	"context"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
)

const (
	// httpWorkers is how many POSTs to subscribers run at once, so a burst of
	// publishes never spawns a goroutine per delivery. A delivery that finds the
	// pool's queue full is dropped and counted as failed, as SNS eventually
	// gives up on a subscriber it cannot keep up with.
	httpWorkers = 8
	// httpPerEndpoint caps concurrent POSTs to one endpoint, so a subscriber
	// that hangs can hold at most this many workers and the rest keep serving
	// other subscribers.
	httpPerEndpoint = 2
	// httpBacklogSize bounds deliveries parked behind saturated endpoints. A
	// delivery that finds it full is dropped and counted as failed.
	httpBacklogSize = 1024
	// httpBacklogPerEndpoint caps one endpoint's share of the backlog, so a
	// hung subscriber can't crowd out other saturated endpoints.
	httpBacklogPerEndpoint = 256
)

// dispatcher keeps the POSTs to each endpoint within httpPerEndpoint. It
// belongs to one state of the mock: Restore replaces it, and a delivery of the
// old one is not sent.
type dispatcher struct {
	mu       sync.Mutex
	inflight map[string]int
	// backlog parks deliveries for an endpoint that already has
	// httpPerEndpoint POSTs in flight; release hands the next one back to the
	// queue, so a saturated endpoint costs no worker and no timer.
	backlog  map[string][]*httpDelivery
	backlogN int
}

func newDispatcher() *dispatcher {
	return &dispatcher{inflight: map[string]int{}, backlog: map[string][]*httpDelivery{}}
}

// acquire takes one of d's endpoint's concurrent-POST slots. When the endpoint
// is saturated, d is parked in its backlog (or dropped when the backlog is
// full) and acquire reports false with parked telling which.
func (disp *dispatcher) acquire(d *httpDelivery) (ok, parked bool) {
	disp.mu.Lock()
	defer disp.mu.Unlock()

	if disp.inflight[d.endpoint] < httpPerEndpoint {
		disp.inflight[d.endpoint]++

		return true, false
	}

	if disp.backlogN >= httpBacklogSize || len(disp.backlog[d.endpoint]) >= httpBacklogPerEndpoint {
		return false, false
	}

	disp.backlog[d.endpoint] = append(disp.backlog[d.endpoint], d)
	disp.backlogN++

	return false, true
}

// release gives up one of endpoint's slots. When a delivery is parked for the
// endpoint, the slot passes straight to it (returned with slotHeld set) so
// deliveries to one endpoint keep their order; otherwise the slot is freed.
func (disp *dispatcher) release(endpoint string) *httpDelivery {
	disp.mu.Lock()
	defer disp.mu.Unlock()

	parked := disp.backlog[endpoint]
	if len(parked) == 0 {
		disp.freeSlotLocked(endpoint)

		return nil
	}

	next := parked[0]
	parked[0] = nil

	if len(parked) == 1 {
		delete(disp.backlog, endpoint)
	} else {
		disp.backlog[endpoint] = parked[1:]
	}

	disp.backlogN--
	next.slotHeld = true

	return next
}

// freeSlot returns a slot that a handed-off delivery held but never used.
func (disp *dispatcher) freeSlot(endpoint string) {
	disp.mu.Lock()
	defer disp.mu.Unlock()

	disp.freeSlotLocked(endpoint)
}

func (disp *dispatcher) freeSlotLocked(endpoint string) {
	disp.inflight[endpoint]--
	if disp.inflight[endpoint] <= 0 {
		delete(disp.inflight, endpoint)
	}
}

// drainBacklog removes and returns every delivery parked for endpoint.
func (disp *dispatcher) drainBacklog(endpoint string) []*httpDelivery {
	disp.mu.Lock()
	defer disp.mu.Unlock()

	parked := disp.backlog[endpoint]
	delete(disp.backlog, endpoint)
	disp.backlogN -= len(parked)

	return parked
}

// dispatcherRef holds the pool the deliveries run on and the current
// dispatcher.
type dispatcherRef struct {
	pool *lifecycle.Pool

	mu  sync.Mutex
	cur *dispatcher
}

func newDispatcherRef(o *config.Options) dispatcherRef {
	return dispatcherRef{pool: lifecycle.NewPool(o, "sns http delivery", httpWorkers, lifecycle.DefaultQueue), cur: newDispatcher()}
}

func (r *dispatcherRef) get() *dispatcher {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.cur
}

// reset abandons every delivery in flight, queued, parked or waiting for a
// retry. Later deliveries use a fresh dispatcher. It comes after the pool's
// reset, since a canceled POST gives its slot back to no one.
func (r *dispatcherRef) reset() {
	r.pool.Reset()

	r.mu.Lock()
	defer r.mu.Unlock()

	r.cur = newDispatcher()
}

// Close stops all http(s) deliveries. Called when the provider is torn down.
func (m *Mock) Close() error {
	return m.disp.pool.Close()
}

// sendHTTP queues a delivery. It never blocks the caller or holds a provider
// lock: when the queue is full the delivery is dropped and recorded as failed.
func (m *Mock) sendHTTP(ctx context.Context, d *httpDelivery) {
	m.enqueue(ctx, m.disp.get(), d)
}

func (m *Mock) enqueue(ctx context.Context, disp *dispatcher, d *httpDelivery) bool {
	if m.disp.pool.Submit(func(ctx context.Context) { m.attempt(ctx, disp, d) }) {
		return true
	}

	m.recordOutcome(ctx, d, false)

	return false
}

// handOff queues the next parked delivery, which already holds the slot its
// predecessor gave up. If the queue is full the slot is freed and, since the
// rest of the endpoint's backlog would have nothing to release it, the backlog
// is failed too.
func (m *Mock) handOff(ctx context.Context, disp *dispatcher, next *httpDelivery) {
	if m.enqueue(ctx, disp, next) {
		return
	}

	disp.freeSlot(next.endpoint)

	for _, d := range disp.drainBacklog(next.endpoint) {
		m.recordOutcome(ctx, d, false)
	}
}

// attempt makes one POST. A retryable failure is rescheduled on a timer, so the
// worker is free for other subscribers while it backs off. A POST that Close or
// Restore canceled is no failed delivery: nothing is recorded.
func (m *Mock) attempt(ctx context.Context, disp *dispatcher, d *httpDelivery) {
	if ctx.Err() != nil || m.disp.get() != disp {
		return
	}

	// A saturated endpoint doesn't get another worker; the delivery waits in
	// that endpoint's backlog without holding one.
	if !m.takeSlot(ctx, disp, d) {
		return
	}

	d.tries++

	retry, ok := m.post(ctx, d)

	if ctx.Err() != nil {
		return
	}

	if next := disp.release(d.endpoint); next != nil {
		m.handOff(ctx, disp, next)
	}

	switch {
	case ok:
		m.recordOutcome(ctx, d, true)
	case retry && d.tries < httpDeliveryAttempts:
		m.disp.pool.After(time.Duration(d.tries)*httpRetryDelay, func() { m.enqueue(ctx, disp, d) })
	default:
		m.recordOutcome(ctx, d, false)
	}
}

// takeSlot gets d a concurrent-POST slot on its endpoint: the one handed to it
// by release, or a free one. A saturated endpoint parks d in its backlog (or
// drops it as failed when the backlog is full) and takeSlot reports false.
func (m *Mock) takeSlot(ctx context.Context, disp *dispatcher, d *httpDelivery) bool {
	if d.slotHeld {
		d.slotHeld = false

		return true
	}

	ok, parked := disp.acquire(d)
	if !ok && !parked {
		m.recordOutcome(ctx, d, false)
	}

	return ok
}

// recordOutcome emits the delivered/failed metric for a finished Notification.
func (m *Mock) recordOutcome(ctx context.Context, d *httpDelivery, ok bool) {
	if d.msgType != msgTypeNotification {
		return
	}

	metric := metricNotificationsDelivered
	if !ok {
		metric = metricNotificationsFailed
	}

	m.emitMetric(ctx, metric, 1, "Count", map[string]string{keyTopicName: d.topicName})
}
