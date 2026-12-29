package alloydb

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// alloydbSnapshot is the full serialized state of the GCP AlloyDB mock. The
// portable rdsdriver stores round-trip through the generic memstore helper keyed
// by resource id; the AlloyDB-native side-stores (clusterExtra/instanceExtra/
// backupExtra) and initial passwords are fully-exported value maps captured
// directly. The wired *config.Options and monitoring backend are intentionally
// not serialized.
type alloydbSnapshot struct {
	Clusters         json.RawMessage          `json:"clusters,omitempty"`
	Instances        json.RawMessage          `json:"instances,omitempty"`
	Backups          json.RawMessage          `json:"backups,omitempty"`
	Databases        json.RawMessage          `json:"databases,omitempty"`
	Users            json.RawMessage          `json:"users,omitempty"`
	ClusterExtra     map[string]clusterExtra  `json:"clusterExtra,omitempty"`
	InstanceExtra    map[string]instanceExtra `json:"instanceExtra,omitempty"`
	BackupExtra      map[string]backupExtra   `json:"backupExtra,omitempty"`
	InitialPasswords map[string]string        `json:"initialPasswords,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// AlloyDB holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap alloydbSnapshot

	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	m.mu.RLock()
	snap.ClusterExtra = m.clusterExtra
	snap.InstanceExtra = m.instanceExtra
	snap.BackupExtra = m.backupExtra
	snap.InitialPasswords = m.initialPasswords
	m.mu.RUnlock()

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *alloydbSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.Instances, m.instances.Snapshot},
		{&snap.Backups, m.backups.Snapshot},
		{&snap.Databases, m.databases.Snapshot},
		{&snap.Users, m.users.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("alloydb: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: cluster,
// instance, and backup ids are preserved so member/child cross-references still
// resolve after a restore.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap alloydbSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("alloydb: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.restoreExtra(&snap)

	return nil
}

func (m *Mock) restoreExtra(snap *alloydbSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if snap.ClusterExtra != nil {
		m.clusterExtra = snap.ClusterExtra
	}

	if snap.InstanceExtra != nil {
		m.instanceExtra = snap.InstanceExtra
	}

	if snap.BackupExtra != nil {
		m.backupExtra = snap.BackupExtra
	}

	if snap.InitialPasswords != nil {
		m.initialPasswords = snap.InitialPasswords
	}
}

func (m *Mock) restoreStores(snap *alloydbSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.Instances, m.instances.LoadSnapshot},
		{snap.Backups, m.backups.LoadSnapshot},
		{snap.Databases, m.databases.LoadSnapshot},
		{snap.Users, m.users.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("alloydb: restore store: %w", err)
		}
	}

	return nil
}

// ReconcileEngines gives every instance an empty real database with its
// cluster's initial user.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.DatabaseEngine == nil {
		return nil
	}

	return reconcile.Each("instance", m.instances.Keys(), func(key string) error {
		return m.reconcileInstance(ctx, key)
	})
}

func (m *Mock) reconcileInstance(ctx context.Context, key string) error {
	inst, ok := m.instances.Get(key)
	if !ok {
		return nil
	}

	release := m.engineOps.HoldKeys(ctx, inst.ClusterID)
	defer release()

	// It may have been deleted while this waited for the key.
	if !m.instances.Has(key) {
		return nil
	}

	host, err := m.provisionInstanceEngine(ctx, inst.ClusterID, inst.ID)
	if err != nil || host == "" {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if cur, ok := m.instances.Get(key); ok {
		cur.Endpoint = host
		m.instances.Set(key, cur)

		extra := m.instanceExtra[key]
		extra.IPAddress = host
		m.instanceExtra[key] = extra
	}

	return nil
}
