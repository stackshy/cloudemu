package redshift

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// redshiftSnapshot is the full serialized state of the AWS Redshift mock. Every
// memstore store holds a fully-exported value type: rdbdriver.Cluster /
// rdbdriver.ClusterSnapshot for the shared resources, and the redshift-package
// ParameterGroup / SubnetGroup (all fields exported) for the redshift-specific
// ones, so each round-trips through the generic memstore helper keyed by its
// resource id/name. The mu-guarded tagsByARN map (ARN -> tag map) lives beside
// the stores and is captured with them. The wired deps (opts, monitoring,
// subnetResolver) and the real DatabaseEngine backing are intentionally not
// serialized: a restored cluster reports its stored endpoint, not a re-provisioned
// engine host.
type redshiftSnapshot struct {
	Clusters         json.RawMessage `json:"clusters,omitempty"`
	ClusterSnapshots json.RawMessage `json:"clusterSnapshots,omitempty"`
	ParameterGroups  json.RawMessage `json:"parameterGroups,omitempty"`
	SubnetGroups     json.RawMessage `json:"subnetGroups,omitempty"`
	EventSubs        json.RawMessage `json:"eventSubscriptions,omitempty"`
	EngineDatabases  json.RawMessage `json:"engineDatabases,omitempty"`

	TagsByARN map[string]map[string]string `json:"tagsByArn,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. Redshift is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap redshiftSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	// The maps are captured by reference, so mu is held until they are encoded.
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap.TagsByARN = m.tagsByARN

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *redshiftSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.ClusterSnapshots, m.clusterSnapshots.Snapshot},
		{&snap.ParameterGroups, m.parameterGroups.Snapshot},
		{&snap.SubnetGroups, m.subnetGroups.Snapshot},
		{&snap.EventSubs, m.eventSubs.Snapshot},
		{&snap.EngineDatabases, m.engineDatabases.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("redshift: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: every cluster
// id, snapshot id, and group name (and the id/name cross-references records hold)
// is preserved, so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap redshiftSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("redshift: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.mu.Lock()
	if snap.TagsByARN != nil {
		m.tagsByARN = snap.TagsByARN
	}

	m.mu.Unlock()

	return nil
}

func (m *Mock) restoreStores(snap *redshiftSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.ClusterSnapshots, m.clusterSnapshots.LoadSnapshot},
		{snap.ParameterGroups, m.parameterGroups.LoadSnapshot},
		{snap.SubnetGroups, m.subnetGroups.LoadSnapshot},
		{snap.EventSubs, m.eventSubs.LoadSnapshot},
		{snap.EngineDatabases, m.engineDatabases.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("redshift: restore store: %w", err)
		}
	}

	return nil
}

// engineDatabase is what the real database of a cluster was made with and no
// operation returns: its name in the engine and the master password.
type engineDatabase struct {
	Name     string `json:"name"`
	Password string `json:"password,omitempty"`
}

// ReconcileEngines gives every cluster that had a real database an empty one. A
// cluster made from a snapshot never had one.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.DatabaseEngine == nil {
		return nil
	}

	return reconcile.Each("cluster", m.clusters.Keys(), func(id string) error {
		release := m.engineOps.HoldKeys(ctx, id)
		defer release()

		cluster, ok := m.clusters.Get(id)
		db, backed := m.engineDatabases.Get(id)

		// Without an entry, the endpoint tells whether an engine backed it.
		if !ok || (!backed && cluster.Endpoint == endpointFor(id)) {
			return nil
		}

		if err := m.provisionEngine(ctx, &cluster, rdbdriver.ClusterConfig{
			ID: id, DatabaseName: db.Name, MasterUsername: cluster.MasterUsername, MasterUserPassword: db.Password,
		}); err != nil {
			return err
		}

		m.finalizeCluster(id, cluster.Endpoint, cluster.Port)

		return nil
	})
}
