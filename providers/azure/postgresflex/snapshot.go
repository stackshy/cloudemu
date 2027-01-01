package postgresflex

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// pgFlexSnapshot is the full serialized state of the Postgres Flexible Server
// mock. Every store holds a fully-exported rdsdriver value, so each round-trips
// through the generic memstore helper keyed by its resource id: cross-references
// (a database/firewall rule's server key) survive. The mutex and the wired
// options/monitoring are intentionally not serialized.
type pgFlexSnapshot struct {
	Instances      json.RawMessage `json:"instances,omitempty"`
	Snapshots      json.RawMessage `json:"snapshots,omitempty"`
	Databases      json.RawMessage `json:"databases,omitempty"`
	FirewallRules  json.RawMessage `json:"firewallRules,omitempty"`
	Configurations json.RawMessage `json:"configurations,omitempty"`
	AdminPasswords json.RawMessage `json:"adminPasswords,omitempty"`

	Administrators   json.RawMessage `json:"administrators,omitempty"`
	VirtualEndpoints json.RawMessage `json:"virtualEndpoints,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Postgres Flex holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap pgFlexSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *pgFlexSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Instances, m.instances.Snapshot},
		{&snap.Snapshots, m.snapshots.Snapshot},
		{&snap.Databases, m.databases.Snapshot},
		{&snap.FirewallRules, m.firewallRules.Snapshot},
		{&snap.Configurations, m.configurations.Snapshot},
		{&snap.AdminPasswords, m.adminPasswords.Snapshot},
		{&snap.Administrators, m.administrators.Snapshot},
		{&snap.VirtualEndpoints, m.virtualEndpoints.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("postgresflex: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds every store under its original keys, so a restored database's
// identity and its server cross-reference still resolve.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap pgFlexSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("postgresflex: parse snapshot: %w", err)
	}

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Instances, m.instances.LoadSnapshot},
		{snap.Snapshots, m.snapshots.LoadSnapshot},
		{snap.Databases, m.databases.LoadSnapshot},
		{snap.FirewallRules, m.firewallRules.LoadSnapshot},
		{snap.Configurations, m.configurations.LoadSnapshot},
		{snap.AdminPasswords, m.adminPasswords.LoadSnapshot},
		{snap.Administrators, m.administrators.LoadSnapshot},
		{snap.VirtualEndpoints, m.virtualEndpoints.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("postgresflex: restore store: %w", err)
		}
	}

	// Older states hold servers without an HA mode, a replication role or a
	// network setting. Every server of theirs is a primary.
	for _, id := range m.instances.Keys() {
		m.instances.Update(id, func(inst rdsdriver.Instance) rdsdriver.Instance {
			inst.HighAvailabilityMode = rdsdriver.HAModeOr(inst.HighAvailabilityMode, inst.MultiAZ)
			inst.PublicNetworkAccess = cmp.Or(inst.PublicNetworkAccess, publicNetworkEnabled)

			if inst.ReplicationRole == "" {
				inst.ReplicationRole, inst.ReplicaCapacity = rolePrimary, maxReplicas
			}

			return inst
		})
	}

	return nil
}

// ReconcileEngines gives every server that had a real database an empty one. A
// server made from a backup never had one. Read replicas share the database of
// their source, so each database is made once.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.DatabaseEngine == nil {
		return nil
	}

	users := map[string][]string{}

	for _, id := range m.instances.Keys() {
		if inst, ok := m.instances.Get(id); ok {
			database := engineDatabase(&inst)
			users[database] = append(users[database], id)
		}
	}

	return reconcile.Each("server", slices.Sorted(maps.Keys(users)), func(database string) error {
		release := m.engineOps.HoldKeys(ctx, append([]string{database}, users[database]...)...)
		defer release()

		return m.reprovision(ctx, database, users[database])
	})
}

// reprovision makes one database again and gives its address to every server
// that uses it.
func (m *Mock) reprovision(ctx context.Context, database string, servers []string) error {
	inst, ok := m.instances.Get(servers[0])
	password, backed := m.adminPasswords.Get(database)

	// Without a password, the endpoint tells whether an engine backed it.
	if !ok || (!backed && inst.Endpoint == flexibleServerEndpoint(inst.ID)) {
		return nil
	}

	inst.ID = database

	if err := dbengine.Reprovision(ctx, m.opts.DatabaseEngine, &inst, password); err != nil {
		return err
	}

	for _, id := range servers {
		m.finalizeInstance(id, inst)
	}

	return nil
}
