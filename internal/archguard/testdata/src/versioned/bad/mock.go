package bad

import (
	"sync"
	"sync/atomic"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
)

type clock interface{ Region() string }

type Mock struct {
	mu      sync.RWMutex
	opts    *config.Options
	peer    clock
	name    string            // want
	seq     atomic.Int64      // want
	tags    map[string]string // want
	alias   []string          // want
	queues  *memstore.Store[*queue]
	swapped *memstore.Store[int] // want
	metrics *metricstore.Store
	parts

	writes *memstore.Counter
}

type parts struct {
	count int // want
}

type queue struct {
	mu   sync.Mutex // want
	name string
}

func New() *Mock {
	writes := memstore.NewCounter()

	return &Mock{
		queues:  memstore.New[*queue](), // want
		swapped: memstore.New[int](memstore.WithCounter(writes)),
		writes:  writes,
	}
}

func (m *Mock) Generation() uint64 { return m.writes.Load() } // want

func (m *Mock) Snapshot() any {
	return []any{
		m.name, m.seq.Load(), m.tags, m.alias, m.queues.Freeze(), m.swapped.Freeze(), m.metrics.Freeze(), m.count,
		m.opts.Clock.Now(), // want
		m.peer.Region(),    // want
	}
}

func (m *Mock) Restore() {}

func (m *Mock) Write(name string) {
	m.name = name
	m.seq.Add(1)
	m.tags[name] = name
	m.count++
	m.swapped = memstore.New[int](memstore.WithCounter(m.writes))

	q := &queue{}
	m.queues.Set(name, q)
	q.name = name // want

	_ = memstore.NewCell(1)                     // want
	_ = itemindex.NewItems[map[string]any](nil) // want
}
