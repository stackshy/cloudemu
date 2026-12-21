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
	// httpBusyDelay is how long a delivery to a saturated endpoint waits before
	// it goes back on the queue. It doesn't count as an attempt.
	httpBusyDelay = 50 * time.Millisecond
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
}

func newDispatcher() *dispatcher {
	ctx, cancel := context.WithCancel(context.Background())

	return &dispatcher{
		ctx: ctx, cancel: cancel,
		queue:    make(chan *httpDelivery, httpQueueSize),
		inflight: map[string]int{},
	}
}

// acquire takes one of endpoint's concurrent-POST slots, reporting false when
// the endpoint already has httpPerEndpoint POSTs in flight.
func (d *dispatcher) acquire(endpoint string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.inflight[endpoint] >= httpPerEndpoint {
		return false
	}

	d.inflight[endpoint]++

	return true
}

func (d *dispatcher) release(endpoint string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.inflight[endpoint]--; d.inflight[endpoint] <= 0 {
		delete(d.inflight, endpoint)
	}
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

func (m *Mock) enqueue(disp *dispatcher, d *httpDelivery) {
	select {
	case disp.queue <- d:
	default:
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

	// A saturated endpoint doesn't get another worker; the delivery waits its
	// turn without holding one.
	if !disp.acquire(d.endpoint) {
		m.requeueAfter(disp, d, httpBusyDelay)

		return
	}

	d.tries++

	retry, ok := m.post(disp.ctx, d)

	disp.release(d.endpoint)

	switch {
	case ok:
		m.recordOutcome(d, true)
	case retry && d.tries < httpDeliveryAttempts && disp.ctx.Err() == nil:
		m.requeueAfter(disp, d, time.Duration(d.tries)*httpRetryDelay)
	default:
		m.recordOutcome(d, false)
	}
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
