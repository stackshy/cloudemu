package memorystore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cache/cacheengine"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// memorystoreSnapshot is the full serialized state of the GCP Memorystore mock:
// every cache instance keyed by name, each carrying its metadata and its stored
// key/value items. The stored *cacheData has an unexported layout (a nested item
// store), so it is promoted to cacheSnapshot; the wired *config.Options and
// monitoring backend are intentionally not serialized.
type memorystoreSnapshot struct {
	Caches map[string]*cacheSnapshot `json:"caches,omitempty"`
}

// cacheSnapshot mirrors cacheData, promoting its unexported item store to an
// exported dump. cacheItem is fully exported, so its store round-trips through
// the generic memstore helper.
type cacheSnapshot struct {
	Info  driver.CacheInfo `json:"info"`
	Items json.RawMessage  `json:"items,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every cache and its items as JSON. Cache values are the
// service's whole state, so they are always captured regardless of IncludeBodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := memorystoreSnapshot{Caches: make(map[string]*cacheSnapshot, m.caches.Len())}

	for name, cd := range m.caches.All() {
		items, err := cd.items.Snapshot()
		if err != nil {
			return nil, fmt.Errorf("memorystore: snapshot items: %w", err)
		}

		snap.Caches[name] = &cacheSnapshot{Info: cd.info, Items: items}
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every cache under its original name with its items intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap memorystoreSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("memorystore: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for name, cs := range snap.Caches {
		cd := &cacheData{info: cs.Info, items: memstore.New[cacheItem](memstore.WithCounter(m.writes))}
		if len(cs.Items) > 0 {
			if err := cd.items.LoadSnapshot(cs.Items); err != nil {
				return fmt.Errorf("memorystore: restore items: %w", err)
			}
		}

		m.caches.Set(name, cd)
	}

	return nil
}

// ReconcileEngines gives every instance an empty real Redis.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.CacheEngine == nil {
		return nil
	}

	return reconcile.Each("instance", m.caches.Keys(), func(name string) error {
		release := m.engineOps.HoldKeys(ctx, name)
		defer release()

		info, err := m.storedInfo(name)
		if err != nil {
			return nil //nolint:nilerr // deleted while this waited for the key
		}

		if err := cacheengine.ProvisionWithToken(ctx, m.opts.CacheEngine, &info, info.PrimaryKey); err != nil {
			return err
		}

		m.mu.Lock()
		defer m.mu.Unlock()

		m.caches.Update(name, func(cur *cacheData) *cacheData {
			next := *cur
			next.info.Endpoint = info.Endpoint

			return &next
		})

		return nil
	})
}
