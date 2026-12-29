package lockcall

import (
	"context"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/outbound"
	snap "github.com/stackshy/cloudemu/v2/internal/snapshot"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type queue struct {
	mu    sync.Mutex
	items []string
}

type Mock struct {
	mu         sync.RWMutex
	queues     map[string]*queue
	monitoring mondriver.Monitoring
	options    mondriver.MetricDatum
	gate       *snap.Gate
	client     outbound.Client
	sender     sender
	topics     *memstore.Store[int]
}

// sender is another service of the provider.
type sender interface {
	Deliver(ctx context.Context) error
}

func (m *Mock) Deliver(ctx context.Context) {
	_ = m.sender.Deliver(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	_ = m.sender.Deliver(ctx) // want
}

// Flush delivers after the unlock, which was deferred later.
func (m *Mock) Flush(ctx context.Context) {
	m.mu.Lock()
	defer func() { m.emit(ctx) }()
	defer m.mu.Unlock()
	defer func() { m.emit(ctx) }() // want
}

// Rename calls a service in a function the store runs under its lock.
func (m *Mock) Rename(ctx context.Context) {
	m.topics.Update("a", func(n int) int {
		_ = m.monitoring.PutMetricData(ctx, nil) // want

		return n + 1
	})

	_, _ = m.topics.Mutate("a", func(*int) error {
		m.emit(ctx) // want

		return nil
	})

	m.emit(ctx)
}

func (m *Mock) post(ctx context.Context) { _, _ = m.client.Do(ctx, outbound.Request{}) }

func (m *Mock) Notify(ctx context.Context) {
	m.post(ctx)

	m.mu.Lock()
	_, _ = m.client.Do(ctx, outbound.Request{}) // want
	m.post(ctx)                                 // want
	m.mu.Unlock()

	m.post(ctx)
}

func (m *Mock) emit(ctx context.Context) {
	_ = m.monitoring.PutMetricData(ctx, nil)
}

func (m *Mock) record(ctx context.Context) { m.emit(ctx) }

func (m *Mock) Put(ctx context.Context, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.queues[name] = &queue{}
	_ = m.monitoring.PutMetricData(ctx, nil) // want
	m.record(ctx)                            // want
}

func (m *Mock) Send(ctx context.Context, name string) {
	m.mu.RLock()
	q := m.queues[name]
	m.mu.RUnlock()

	m.emit(ctx)

	q.mu.Lock()
	q.items = append(q.items, "x")

	if len(q.items) > 10 {
		q.mu.Unlock()
		m.emit(ctx)

		return
	}

	if len(q.items) > 5 {
		m.emit(ctx) // want
	}
	q.mu.Unlock()
}

func (m *Mock) Background(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()

	go m.emit(ctx)

	for range m.queues {
		m.record(ctx) // want
	}
}

func (m *Mock) wait(ctx context.Context) { defer snap.Park(ctx)() }

func (m *Mock) Poll(ctx context.Context) {
	m.mu.Lock()
	resume := snap.Park(ctx) // want
	m.mu.Unlock()

	defer resume()

	m.wait(ctx)

	m.mu.RLock()
	m.wait(ctx) // want
	m.mu.RUnlock()
}

func (m *Mock) Job(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_, exit := m.gate.EnterContext(ctx, "job") // want
	exit()
}

// gateless has no service field; a Park under its lock is still flagged.
type gateless struct {
	mu sync.Mutex
	n  int
}

func (g *gateless) Wait(ctx context.Context) {
	g.mu.Lock()
	g.n++
	g.mu.Unlock()

	snap.Park(ctx)()

	g.mu.Lock()
	defer g.mu.Unlock()

	snap.Park(ctx)() // want
}

// database reaches a real engine through the helper package, through the
// option and through a local that holds it.
type database struct {
	mu        sync.RWMutex
	ops       idempotency.Keys
	opts      *config.Options
	instances map[string]rdsdriver.Instance
}

func (d *database) Delete(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	inst := d.instances[id]
	if d.opts.DatabaseEngine != nil && dbengine.IsPostgresFamily(inst.Engine) {
		delete(d.instances, id)
	}

	return dbengine.Deprovision(ctx, d.opts.DatabaseEngine, &inst) // want
}

func (d *database) teardown(ctx context.Context, id string) error {
	return d.opts.DatabaseEngine.Deprovision(ctx, id)
}

func (d *database) DeleteAll(ctx context.Context) {
	engine := d.opts.DatabaseEngine

	d.mu.Lock()

	for id := range d.instances {
		_ = d.teardown(ctx, id)         // want
		_ = engine.Deprovision(ctx, id) // want
	}

	d.instances = nil
	d.mu.Unlock()

	_ = engine.Deprovision(ctx, "last")
	_ = d.teardown(ctx, "last")
}

// Resize orders its engine work by key; the key is taken before the lock.
func (d *database) Resize(ctx context.Context, id string) error {
	release := d.ops.HoldKeys(ctx, id)
	defer release()

	d.mu.RLock()
	inst := d.instances[id]
	d.mu.RUnlock()

	return dbengine.RotatePassword(ctx, d.opts.DatabaseEngine, &inst, "x")
}

func (d *database) Rename(ctx context.Context, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	defer d.ops.HoldKeys(ctx, id)() // want
	_ = d.Resize(ctx, id)           // want
}

// recordLater hands the metric to the boundary of the call, so its callers may hold
// the lock.
func (m *Mock) recordLater(ctx context.Context) {
	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, nil) })
}

func (m *Mock) CreateRecorded(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.recordLater(ctx)
	lifecycle.Defer(ctx, m.emit)
	func() { _ = m.monitoring.PutMetricData(ctx, nil) }() // want
}
