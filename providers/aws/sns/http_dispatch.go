package sns

import (
	"context"
	"sync"
	"time"
)

const (
	// httpWorkers is the fixed number of goroutines that POST to subscribers, so
	// a burst of publishes never spawns a goroutine per delivery.
	httpWorkers = 8
	// httpQueueSize bounds deliveries waiting for a worker. A delivery that
	// finds the queue full is dropped and counted as failed, as SNS eventually
	// gives up on a subscriber it cannot keep up with.
	httpQueueSize = 1024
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

// dispatcher is one generation of the delivery pipeline: a bounded queue drained
// by a fixed worker pool, all tied to one cancelable context. Restore and Close
// cancel the generation, so no POST starts after them.
type dispatcher struct {
	ctx    context.Context //nolint:containedctx // the generation's lifetime, canceled on Restore/Close
	cancel context.CancelFunc
	queue  chan *httpDelivery
	once   sync.Once

	mu       sync.Mutex
	inflight map[string]int
	// backlog parks deliveries for an endpoint that already has
	// httpPerEndpoint POSTs in flight; release hands the next one back to the
	// queue, so a saturated endpoint costs no worker and no timer.
	backlog  map[string][]*httpDelivery
	backlogN int
}

func newDispatcher() *dispatcher {
	ctx, cancel := context.WithCancel(context.Background())

	return &dispatcher{
		ctx: ctx, cancel: cancel,
		queue:    make(chan *httpDelivery, httpQueueSize),
		inflight: map[string]int{},
		backlog:  map[string][]*httpDelivery{},
	}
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

// requeueAfter puts d back on the queue after delay unless the generation has
// been canceled by then.
func (m *Mock) requeueAfter(disp *dispatcher, d *httpDelivery, delay time.Duration) {
	time.AfterFunc(delay, func() {
		if disp.ctx.Err() == nil {
			m.enqueue(disp, d)
		}
	})
}

// dispatcherRef holds the current generation; the zero value creates it lazily.
type dispatcherRef struct {
	mu     sync.Mutex
	cur    *dispatcher
	closed bool
}

func (r *dispatcherRef) get() *dispatcher {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return nil
	}

	if r.cur == nil {
		r.cur = newDispatcher()
	}

	return r.cur
}

// reset cancels the current generation (in-flight and queued deliveries are
// abandoned); the next delivery starts a fresh one. With final set, the Mock
// accepts no further deliveries.
func (r *dispatcherRef) reset(final bool) {
	r.mu.Lock()
	cur := r.cur
	r.cur = nil
	r.closed = r.closed || final
	r.mu.Unlock()

	if cur != nil {
		cur.cancel()
	}
}

// Close stops all http(s) deliveries. Called when the provider is torn down.
func (m *Mock) Close() error {
	m.disp.reset(true)

	return nil
}

// sendHTTP queues a delivery. It never blocks the caller or holds a provider
// lock: when the queue is full the delivery is dropped and recorded as failed.
func (m *Mock) sendHTTP(d *httpDelivery) {
	disp := m.disp.get()
	if disp == nil {
		return
	}

	disp.once.Do(func() {
		for range httpWorkers {
			go m.worker(disp)
		}
	})

	m.enqueue(disp, d)
}

func (m *Mock) enqueue(disp *dispatcher, d *httpDelivery) bool {
	select {
	case disp.queue <- d:
		return true
	default:
		m.recordOutcome(d, false)

		return false
	}
}

// handOff queues the next parked delivery, which already holds the slot its
// predecessor gave up. If the queue is full the slot is freed and, since the
// rest of the endpoint's backlog would have nothing to release it, the backlog
// is failed too.
func (m *Mock) handOff(disp *dispatcher, next *httpDelivery) {
	if m.enqueue(disp, next) {
		return
	}

	disp.freeSlot(next.endpoint)

	for _, d := range disp.drainBacklog(next.endpoint) {
		m.recordOutcome(d, false)
	}
}

func (m *Mock) worker(disp *dispatcher) {
	for {
		select {
		case <-disp.ctx.Done():
			return
		case d := <-disp.queue:
			m.attempt(disp, d)
		}
	}
}

// attempt makes one POST. A retryable failure is rescheduled on a timer, so the
// worker is free for other subscribers while it backs off.
func (m *Mock) attempt(disp *dispatcher, d *httpDelivery) {
	if disp.ctx.Err() != nil {
		return
	}

	// A saturated endpoint doesn't get another worker; the delivery waits in
	// that endpoint's backlog without holding one.
	if !m.takeSlot(disp, d) {
		return
	}

	d.tries++

	retry, ok := m.post(disp.ctx, d)

	if next := disp.release(d.endpoint); next != nil && disp.ctx.Err() == nil {
		m.handOff(disp, next)
	}

	switch {
	case ok:
		m.recordOutcome(d, true)
	case retry && d.tries < httpDeliveryAttempts && disp.ctx.Err() == nil:
		m.requeueAfter(disp, d, time.Duration(d.tries)*httpRetryDelay)
	default:
		m.recordOutcome(d, false)
	}
}

// takeSlot gets d a concurrent-POST slot on its endpoint: the one handed to it
// by release, or a free one. A saturated endpoint parks d in its backlog (or
// drops it as failed when the backlog is full) and takeSlot reports false.
func (m *Mock) takeSlot(disp *dispatcher, d *httpDelivery) bool {
	if d.slotHeld {
		d.slotHeld = false

		return true
	}

	ok, parked := disp.acquire(d)
	if !ok && !parked {
		m.recordOutcome(d, false)
	}

	return ok
}

// recordOutcome emits the delivered/failed metric for a finished Notification.
func (m *Mock) recordOutcome(d *httpDelivery, ok bool) {
	if d.msgType != msgTypeNotification {
		return
	}

	metric := metricNotificationsDelivered
	if !ok {
		metric = metricNotificationsFailed
	}

	m.emitMetric(metric, 1, "Count", map[string]string{keyTopicName: d.topicName})
}
