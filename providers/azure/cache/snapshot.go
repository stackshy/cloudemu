package cache

import (
	"cmp"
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

// cacheSnapshot is the full serialized state of the Azure Cache mock: every
// cache instance keyed by name, each carrying its info and its key/value items.
// cacheData is unexported, so it is promoted to an exported form; the items store
// round-trips through the generic memstore helper (cacheItem has only exported
// fields). The wired options/monitoring are intentionally not serialized.
type cacheSnapshot struct {
	Caches map[string]*cacheDataSnapshot `json:"caches,omitempty"`
}

// cacheDataSnapshot is the exported form of cacheData.
type cacheDataSnapshot struct {
	Info          driver.CacheInfo               `json:"info"`
	Items         json.RawMessage                `json:"items,omitempty"`
	PatchSchedule []driver.PatchScheduleEntry    `json:"patchSchedule,omitempty"`
	FirewallRules map[string]driver.FirewallRule `json:"firewallRules,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every cache instance's state as JSON. IncludeBodies is unused:
// the cached items are the resource, so they are always captured.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := cacheSnapshot{Caches: make(map[string]*cacheDataSnapshot, m.caches.Len())}

	for name, cd := range m.caches.All() {
		items, err := cd.items.Snapshot()
		if err != nil {
			return nil, fmt.Errorf("cache: snapshot items: %w", err)
		}

		snap.Caches[name] = &cacheDataSnapshot{
			Info: cd.info, Items: items, PatchSchedule: cd.patch, FirewallRules: cd.fw,
		}
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every cache instance under its original name with its items
// intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cacheSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cache: parse snapshot: %w", err)
	}

	for name, cs := range snap.Caches {
		cd := &cacheData{
			info: cs.Info, items: memstore.New[cacheItem](memstore.WithCounter(m.writes)), patch: cs.PatchSchedule, fw: cs.FirewallRules,
		}
		// Older states hold only what the request named.
		cd.info.Location = cmp.Or(cd.info.Location, defaultLocation)
		cd.info.RedisVersion = cmp.Or(cd.info.RedisVersion, defaultRedisVersion)

		if len(cs.Items) > 0 {
			if err := cd.items.LoadSnapshot(cs.Items); err != nil {
				return fmt.Errorf("cache: restore items: %w", err)
			}
		}

		m.caches.Set(name, cd)
	}

	return nil
}

// ReconcileEngines gives every cache an empty real Redis.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.CacheEngine == nil {
		return nil
	}

	return reconcile.Each("cache", m.caches.Keys(), func(name string) error {
		cd, ok := m.caches.Get(name)
		if !ok {
			return nil
		}

		info := cd.info
		if err := cacheengine.Provision(ctx, m.opts.CacheEngine, &info); err != nil {
			return err
		}

		if !m.caches.Update(name, func(cur *cacheData) *cacheData {
			next := *cur
			next.info.Endpoint = info.Endpoint

			return &next
		}) {
			// Deleted meanwhile: nobody would remove this server.
			return cacheengine.Deprovision(ctx, m.opts.CacheEngine, &info)
		}

		return nil
	})
}
