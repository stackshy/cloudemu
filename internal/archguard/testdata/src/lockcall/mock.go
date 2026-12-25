package lockcall

import (
	"context"
	"sync"

	snap "github.com/stackshy/cloudemu/v2/internal/snapshot"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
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
