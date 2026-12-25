// archguard:path providers/fixture/snapcover/mock.go
package snapcover

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"sync"
	"sync/atomic"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	snap "github.com/stackshy/cloudemu/v2/internal/snapshot"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

type upload struct{ parts [][]byte }

type bucket struct {
	Name    string
	Tags    map[string]string
	uploads map[string]*upload // want
	version int
}

type entry struct {
	Value string
	seq   int
}

func (e *entry) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Value string
		Seq   int
	}{e.Value, e.seq})
}

type publisher interface{ Publish(string) }

// seam holds only wiring, so a field of its type is not state.
type seam struct{ pub publisher }

type Mock struct {
	mu         sync.RWMutex
	opts       *config.Options
	monitoring mondriver.Monitoring
	events     seam
	onChange   func(string)
	done       chan struct{}

	buckets *memstore.Store[*bucket]
	entries map[string]*entry
	lost    *memstore.Store[string] // want
	region  string                  // want
	counter atomic.Int64            // want
	key     *rsa.PrivateKey         // want
	saved   int64
}

type snapshot struct {
	Buckets map[string]*bucket
	Entries map[string]*entry
	Saved   int64
}

func (m *Mock) Snapshot(context.Context, snap.Options) (snap.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snap.Encoded(snapshot{Buckets: m.buckets.All(), Entries: m.entries, Saved: m.savedValue()})
}

func (m *Mock) savedValue() int64 {
	for _, b := range m.buckets.All() {
		_ = b.version
	}

	return m.saved
}

func (m *Mock) Restore(context.Context, snap.Segment) error { return nil }

// notSnapshottable has no Snapshot method, so its fields are out of scope.
type notSnapshottable struct {
	store map[string]string
}
