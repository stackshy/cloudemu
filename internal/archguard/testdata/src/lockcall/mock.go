package lockcall

import (
	"context"
	"sync"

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
