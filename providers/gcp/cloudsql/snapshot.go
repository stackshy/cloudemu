package cloudsql

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// cloudsqlSnapshot is the full serialized state of the GCP Cloud SQL mock. Every
// stored value type is fully exported, so the stores round-trip through the
// generic memstore helper keyed by project and resource id; the mu-guarded backup sequence
// and per-instance root passwords are captured alongside. The wired
// *config.Options and monitoring backend are intentionally not serialized.
type cloudsqlSnapshot struct {
	Instances     json.RawMessage   `json:"instances,omitempty"`
	Snapshots     json.RawMessage   `json:"snapshots,omitempty"`
	Databases     json.RawMessage   `json:"databases,omitempty"`
	Users         json.RawMessage   `json:"users,omitempty"`
	SSLCerts      json.RawMessage   `json:"sslCerts,omitempty"`
	BackupSeq     int64             `json:"backupSeq,omitempty"`
	RootPasswords map[string]string `json:"rootPasswords,omitempty"`
	Leftovers     map[string]string `json:"leftovers,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Cloud SQL holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap cloudsqlSnapshot

	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	m.mu.RLock()
	snap.BackupSeq = m.backupSeq
	snap.RootPasswords = m.rootPasswords
	snap.Leftovers = maps.Clone(m.leftovers)
	m.mu.RUnlock()

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *cloudsqlSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Instances, m.instances.Snapshot},
		{&snap.Snapshots, m.snapshots.Snapshot},
		{&snap.Databases, m.databases.Snapshot},
		{&snap.Users, m.users.Snapshot},
		{&snap.SSLCerts, m.sslCerts.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("cloudsql: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: every
// instance/database/user/snapshot id is preserved so cross-references still
// resolve after a restore.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cloudsqlSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudsql: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.backupSeq = snap.BackupSeq

	if snap.RootPasswords != nil {
		m.rootPasswords = snap.RootPasswords
	}

	m.leftovers = map[string]string{}
	maps.Copy(m.leftovers, snap.Leftovers)

	return nil
}

func (m *Mock) restoreStores(snap *cloudsqlSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Instances, m.instances.LoadSnapshot},
		{snap.Snapshots, m.snapshots.LoadSnapshot},
		{snap.Databases, m.databases.LoadSnapshot},
		{snap.Users, m.users.LoadSnapshot},
		{snap.SSLCerts, m.sslCerts.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("cloudsql: restore store: %w", err)
		}
	}

	return nil
}

// ReconcileEngines gives every instance an empty real database with the root
// password it had.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.DatabaseEngine == nil {
		return nil
	}

	m.separateDatabases(ctx)

	return reconcile.Each("instance", m.instances.Keys(), func(key string) error {
		_, name, _ := scope.Split(key)

		release := m.engineOps.HoldKeys(ctx, name)
		defer release()

		m.mu.RLock()
		inst, ok := m.instances.Get(key)
		password := m.rootPasswords[key]
		m.mu.RUnlock()

		if !ok {
			return nil
		}

		proj, _, _ := scope.Split(key)
		instCtx := scope.WithProject(ctx, proj)

		backing := inst
		backing.ID = m.engineID(instCtx, &inst)

		if err := dbengine.Reprovision(ctx, m.opts.DatabaseEngine, &backing, password); err != nil {
			return err
		}

		inst.Endpoint, inst.Port = backing.Endpoint, backing.Port
		m.finalizeInstance(key, inst)

		return nil
	})
}

// separateDatabases gives each instance but the first of a name shared by
// several projects a database of its own. A state saved without an engine has
// none assigned.
func (m *Mock) separateDatabases(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()

	keys := m.instances.Keys()
	slices.Sort(keys)

	bare := map[string]bool{}

	for _, key := range keys {
		inst, ok := m.instances.Get(key)
		if !ok {
			continue
		}

		proj, _, _ := scope.Split(key)

		if m.engineID(scope.WithProject(ctx, proj), &inst) != inst.ID {
			continue
		}

		if bare[inst.ID] {
			inst.DBName = qualifiedDatabase(proj, inst.ID)
			m.instances.Set(key, inst)
		}

		bare[inst.ID] = true
	}
}
