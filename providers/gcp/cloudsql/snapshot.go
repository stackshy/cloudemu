package cloudsql

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// cloudsqlSnapshot is the full serialized state of the GCP Cloud SQL mock. Every
// stored value type is fully exported, so the stores round-trip through the
// generic memstore helper keyed by project and resource id; the mu-guarded backup sequence
// and per-instance root passwords are captured alongside. The wired
// *config.Options and monitoring backend are intentionally not serialized.
type cloudsqlSnapshot struct {
	// ProjectScoped marks keys that carry the owning project. It is absent from
	// snapshots taken before project scoping.
	ProjectScoped bool              `json:"projectScoped,omitempty"`
	Instances     json.RawMessage   `json:"instances,omitempty"`
	Snapshots     json.RawMessage   `json:"snapshots,omitempty"`
	Databases     json.RawMessage   `json:"databases,omitempty"`
	Users         json.RawMessage   `json:"users,omitempty"`
	SSLCerts      json.RawMessage   `json:"sslCerts,omitempty"`
	BackupSeq     int64             `json:"backupSeq,omitempty"`
	RootPasswords map[string]string `json:"rootPasswords,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused:
// Cloud SQL holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	snap := cloudsqlSnapshot{ProjectScoped: true}

	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	m.mu.RLock()
	snap.BackupSeq = m.backupSeq
	snap.RootPasswords = m.rootPasswords
	m.mu.RUnlock()

	return json.Marshal(snap)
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
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap cloudsqlSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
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

	if !snap.ProjectScoped {
		m.adoptLegacyRecordsLocked()
	}

	return nil
}

// adoptLegacyRecordsLocked places every record restored from a snapshot taken
// before project scoping in the default project. The caller holds the lock.
func (m *Mock) adoptLegacyRecordsLocked() {
	n := adoptLegacy(m.instances, m.opts.ProjectID)
	n += adoptLegacy(m.snapshots, m.opts.ProjectID)
	n += adoptLegacy(m.databases, m.opts.ProjectID)
	n += m.adoptLegacyUsersLocked()
	n += adoptLegacy(m.sslCerts, m.opts.ProjectID)

	passwords := make(map[string]string, len(m.rootPasswords))
	for id, password := range m.rootPasswords {
		passwords[projectctx.Key(m.opts.ProjectID, id)] = password
	}

	m.rootPasswords = passwords

	projectctx.WarnAdopted("cloudsql", n, m.opts.ProjectID)
}

// adoptLegacyUsersLocked re-keys restored users, whose old keys held neither the
// project nor the host, and returns how many it moved. It runs after the
// instances were adopted. The caller holds the lock.
func (m *Mock) adoptLegacyUsersLocked() int {
	all := m.users.All()
	for key := range all {
		m.users.Delete(key)
	}

	for _, user := range all {
		instanceKey := projectctx.Key(m.opts.ProjectID, user.Instance)
		inst, _ := m.instances.Get(instanceKey)
		m.users.Set(userKey(instanceKey, &inst, user.Name, user.Host), user)
	}

	return len(all)
}

// adoptLegacy prefixes every key of store with project and returns how many
// records it moved.
func adoptLegacy[T any](store *memstore.Store[T], project string) int {
	all := store.All()
	for key := range all {
		store.Delete(key)
	}

	for key, v := range all {
		store.Set(projectctx.Key(project, key), v)
	}

	return len(all)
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
