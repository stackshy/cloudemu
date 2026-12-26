package elasticache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cache/cacheengine"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// persistSnapshot is the full serialized state of the ElastiCache mock (named to
// avoid colliding with the domain CreateSnapshot backup type). The caches store
// holds an unexported *cacheData whose nested items store (key→value entries)
// must be captured, so it is promoted; the other stores hold fully-exported
// types (driver.SubnetGroup/ReplicationGroup/Snapshot and the exported
// ParameterGroup) and round-trip through the generic memstore helper. tagsByARN
// carries the resource tags kept beside the stores. The mutexes and the wired
// deps (opts, monitoring, subnetResolver) are not serialized.
type persistSnapshot struct {
	Caches            map[string]*cacheDataSnapshot `json:"caches,omitempty"`
	SubnetGroups      json.RawMessage               `json:"subnetGroups,omitempty"`
	ReplicationGroups json.RawMessage               `json:"replicationGroups,omitempty"`
	ParameterGroups   json.RawMessage               `json:"parameterGroups,omitempty"`
	Snapshots         json.RawMessage               `json:"snapshots,omitempty"`
	Users             json.RawMessage               `json:"users,omitempty"`
	UserGroups        json.RawMessage               `json:"userGroups,omitempty"`
	Serverless        json.RawMessage               `json:"serverless,omitempty"`
	ServerlessSnaps   json.RawMessage               `json:"serverlessSnapshots,omitempty"`
	Events            []cachedriver.Event           `json:"events,omitempty"`
	TagsByARN         map[string]map[string]string  `json:"tagsByArn,omitempty"`
}

// cacheDataSnapshot mirrors cacheData: its info is exported, and its items store
// (whose value type cacheItem has only exported fields) round-trips through the
// generic memstore helper.
type cacheDataSnapshot struct {
	Info  cachedriver.CacheInfo `json:"info"`
	Items json.RawMessage       `json:"items,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. Cache entry values
// are the payload and are always captured.
//
// It holds mu for the whole capture (including the marshal, since the tag map
// is captured by reference), so it never sees a half-applied create or delete.
// A cluster or replication group whose real engine is still being provisioned
// or torn down is not part of the captured state.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var snap persistSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	caches, err := m.snapshotCaches()
	if err != nil {
		return nil, err
	}

	snap.Caches = caches

	snap.TagsByARN = m.tagsByARN
	snap.Events = m.events

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotCaches() (map[string]*cacheDataSnapshot, error) {
	if m.caches.Len() == 0 {
		return nil, nil
	}

	out := make(map[string]*cacheDataSnapshot, m.caches.Len())

	for id, cd := range m.caches.All() {
		items, err := cd.items.Snapshot()
		if err != nil {
			return nil, fmt.Errorf("elasticache: snapshot cache items: %w", err)
		}

		out[id] = &cacheDataSnapshot{Info: cd.info, Items: items}
	}

	return out, nil
}

func (m *Mock) snapshotStores(snap *persistSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.SubnetGroups, m.subnetGroups.Snapshot},
		{&snap.ReplicationGroups, m.replicationGroups.Snapshot},
		{&snap.ParameterGroups, m.parameterGroups.Snapshot},
		{&snap.Snapshots, m.snapshots.Snapshot},
		{&snap.Users, m.users.Snapshot},
		{&snap.UserGroups, m.userGroups.Snapshot},
		{&snap.Serverless, m.serverless.Snapshot},
		{&snap.ServerlessSnaps, m.serverlessSnaps.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("elasticache: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: every cluster,
// replication group, snapshot and cache entry key is preserved.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap persistSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("elasticache: parse snapshot: %w", err)
	}

	// Restore swaps every store in one critical section, so it is serialized
	// against in-flight creates and deletes.
	m.mu.Lock()
	defer m.mu.Unlock()

	m.clearStores()

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	if err := m.restoreCaches(snap.Caches); err != nil {
		return err
	}

	m.ensureDefaultUser()

	m.tagsByARN = snap.TagsByARN
	if m.tagsByARN == nil {
		m.tagsByARN = make(map[string]map[string]string)
	}

	m.events = snap.Events

	return nil
}

// clearStores empties every store so a restore replaces the mock's state with
// the snapshot's rather than merging into it. The caller holds mu.
func (m *Mock) clearStores() {
	m.caches.Clear()
	m.subnetGroups.Clear()
	m.replicationGroups.Clear()
	m.parameterGroups.Clear()
	m.snapshots.Clear()
	m.users.Clear()
	m.userGroups.Clear()
	m.serverless.Clear()
	m.serverlessSnaps.Clear()
}

// ensureDefaultUser puts the built-in default user back when the restored state
// does not carry it, as an empty section does. The caller holds mu.
func (m *Mock) ensureDefaultUser() {
	if !m.users.Has(defaultUserID) {
		m.users.Set(defaultUserID, newUserStore().All()[defaultUserID])
	}
}

func (m *Mock) restoreCaches(caches map[string]*cacheDataSnapshot) error {
	for id, cs := range caches {
		cd := &cacheData{info: cs.Info, items: memstore.New[cacheItem]()}
		if len(cs.Items) > 0 {
			if err := cd.items.LoadSnapshot(cs.Items); err != nil {
				return fmt.Errorf("elasticache: restore cache items: %w", err)
			}
		}

		m.caches.Set(id, cd)
	}

	return nil
}

func (m *Mock) restoreStores(snap *persistSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.SubnetGroups, m.subnetGroups.LoadSnapshot},
		{snap.ReplicationGroups, m.replicationGroups.LoadSnapshot},
		{snap.ParameterGroups, m.parameterGroups.LoadSnapshot},
		{snap.Snapshots, m.snapshots.LoadSnapshot},
		{snap.Users, m.users.LoadSnapshot},
		{snap.UserGroups, m.userGroups.LoadSnapshot},
		{snap.Serverless, m.serverless.LoadSnapshot},
		{snap.ServerlessSnaps, m.serverlessSnaps.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("elasticache: restore store: %w", err)
		}
	}

	return nil
}

// ReconcileEngines gives every cache cluster and replication group an empty
// real server. A serverless cache never has one.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.CacheEngine == nil {
		return nil
	}

	return errors.Join(
		reconcile.Each("cache cluster", m.caches.Keys(), func(name string) error { return m.reconcileCache(ctx, name) }),
		reconcile.Each("replication group", m.replicationGroups.Keys(), func(id string) error { return m.reconcileGroup(ctx, id) }),
	)
}

func (m *Mock) reconcileCache(ctx context.Context, name string) error {
	cd, ok := m.caches.Get(name)
	if !ok {
		return nil
	}

	info := cd.info
	if err := cacheengine.Provision(ctx, m.opts.CacheEngine, &info); err != nil {
		return err
	}

	m.mu.Lock()
	kept := m.caches.Update(name, func(cur *cacheData) *cacheData {
		next := *cur
		next.info.Endpoint = info.Endpoint

		return &next
	})
	m.mu.Unlock()

	return m.dropUnless(ctx, kept, &info)
}

func (m *Mock) reconcileGroup(ctx context.Context, id string) error {
	rg, ok := m.replicationGroups.Get(id)
	if !ok {
		return nil
	}

	info := cachedriver.CacheInfo{Name: id, Engine: rg.Engine}

	if err := m.provisionPrimaryEndpoint(ctx, &rg); err != nil {
		return err
	}

	m.mu.Lock()
	//nolint:gocritic // hugeParam: the store holds groups by value.
	kept := m.replicationGroups.Update(id, func(cur cachedriver.ReplicationGroup) cachedriver.ReplicationGroup {
		cur.PrimaryAddress, cur.PrimaryPort = rg.PrimaryAddress, rg.PrimaryPort
		cur.ConfigurationAddress, cur.ConfigurationPort = rg.ConfigurationAddress, rg.ConfigurationPort

		return cur
	})
	m.mu.Unlock()

	return m.dropUnless(ctx, kept, &info)
}

// dropUnless removes the server of a resource that was deleted while the
// server started: nobody else would.
func (m *Mock) dropUnless(ctx context.Context, kept bool, info *cachedriver.CacheInfo) error {
	if kept {
		return nil
	}

	return cacheengine.Deprovision(ctx, m.opts.CacheEngine, info)
}
