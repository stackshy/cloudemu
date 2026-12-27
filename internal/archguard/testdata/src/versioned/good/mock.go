package good

import (
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
)

type Mock struct {
	mu      sync.RWMutex
	opts    *config.Options
	region  string
	queues  *memstore.Store[*queue]
	limit   *memstore.Cell[int]
	metrics *metricstore.Store
	recent  *memstore.Store[int]

	writes *memstore.Counter
}

type queue struct {
	name     string
	messages *memstore.Store[string]
}

func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		opts:    opts,
		region:  opts.Region,
		queues:  memstore.New[*queue](counted),
		limit:   memstore.NewCell(1, counted),
		metrics: metricstore.New(opts.Clock, metricstore.Policy{}),
		recent:  memstore.New[int](),
		writes:  writes,
	}
}

func (m *Mock) Generation() uint64 { return m.writes.Load() + m.metrics.Generation() }

func (m *Mock) Snapshot() any {
	return []any{m.region, m.queues.Freeze(), m.limit.Load(), m.metrics.Freeze()}
}

func (m *Mock) Restore() { m.queues = memstore.New[*queue](memstore.WithCounter(m.writes)) }

func (m *Mock) Create(name string) {
	q := &queue{name: name, messages: memstore.New[string](memstore.WithCounter(m.writes))}
	q.name = name
	m.queues.Set(name, q)

	q = &queue{}
	q.name = m.opts.Clock.Now().String()
}
