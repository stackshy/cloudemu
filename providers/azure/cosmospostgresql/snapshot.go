package cosmospostgresql

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// cpgSnapshot is the full serialized state of the Cosmos DB for PostgreSQL mock.
// Every store holds a fully-exported cpgdriver value type, so each round-trips
// through the generic memstore helper keyed by its composite ARM key. The
// mu-guarded coordinatorHosts map (clusterKey -> reachable coordinator host when
// a real DatabaseEngine backs the cluster) is captured beside them. The wired
// opts are not serialized.
type cpgSnapshot struct {
	Clusters       json.RawMessage   `json:"clusters,omitempty"`
	FirewallRules  json.RawMessage   `json:"firewallRules,omitempty"`
	Roles          json.RawMessage   `json:"roles,omitempty"`
	PrivateEPs     json.RawMessage   `json:"privateEps,omitempty"`
	ServerConfigs  json.RawMessage   `json:"serverConfigs,omitempty"`
	AdminPasswords json.RawMessage   `json:"adminPasswords,omitempty"`
	Coordinators   map[string]string `json:"coordinators,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Cosmos PostgreSQL holds resource metadata, not bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap cpgSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.FirewallRules, m.firewallRules.Snapshot},
		{&snap.Roles, m.roles.Snapshot},
		{&snap.PrivateEPs, m.privateEPs.Snapshot},
		{&snap.ServerConfigs, m.serverConfigs.Snapshot},
		{&snap.AdminPasswords, m.adminPasswords.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("cosmospostgresql: snapshot store: %w", err)
		}

		*d.dst = b
	}

	m.mu.RLock()
	if len(m.coordinatorHosts) > 0 {
		snap.Coordinators = m.coordinatorHosts
	}
	m.mu.RUnlock()

	return snapshot.Encoded(snap)
}

// Restore rebuilds the mock's state under the original identities: every cluster,
// firewall rule, role, private-endpoint, and server-configuration composite key
// is preserved so a client's identifiers still resolve.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cpgSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cosmospostgresql: parse snapshot: %w", err)
	}

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.FirewallRules, m.firewallRules.LoadSnapshot},
		{snap.Roles, m.roles.LoadSnapshot},
		{snap.PrivateEPs, m.privateEPs.LoadSnapshot},
		{snap.ServerConfigs, m.serverConfigs.LoadSnapshot},
		{snap.AdminPasswords, m.adminPasswords.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("cosmospostgresql: restore store: %w", err)
		}
	}

	if snap.Coordinators != nil {
		m.mu.Lock()
		m.coordinatorHosts = snap.Coordinators
		m.mu.Unlock()
	}

	return nil
}

// ReconcileEngines gives every cluster that had a real database an empty one. A
// read replica never has one.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.DatabaseEngine == nil {
		return nil
	}

	return reconcile.Each("cluster", m.clusters.Keys(), func(key string) error { return m.reconcileCluster(ctx, key) })
}

func (m *Mock) reconcileCluster(ctx context.Context, key string) error {
	m.mu.RLock()
	c, ok := m.clusters.Get(key)
	password, backed := m.adminPasswords.Get(key)
	// A snapshot of an older version has the host and no password.
	backed = ok && (backed || m.coordinatorHosts[key] != "")
	m.mu.RUnlock()

	if !backed {
		return nil
	}

	host, err := m.provisionCoordinator(ctx, c.Name, password)
	if err != nil {
		return err
	}

	m.mu.Lock()

	kept := m.clusters.Has(key)
	if kept {
		m.coordinatorHosts[key] = host
	}

	m.mu.Unlock()

	if kept {
		return nil
	}

	// Deleted meanwhile: nobody would remove this database.
	return dbengine.Deprovision(ctx, m.opts.DatabaseEngine, &rdsdriver.Instance{ID: c.Name, Engine: enginePostgres})
}
