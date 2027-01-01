package rds

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// rdsSnapshot is the full serialized state of the AWS RDS mock. Every memstore
// store holds a fully-exported rdsdriver type, so each round-trips through the
// generic memstore helper keyed by its resource id. The mu-guarded maps carry
// state that lives beside the stores: clusterCreds (unexported value type, so
// promoted), groupTags, and rootPasswords. The in-flight settle overlays
// (instSettle/snapSettle), the transient lastSample metric clock, the pending
// notification queue and the wired deps (opts, subnetResolver, monitoring)
// are intentionally not serialized. A restored record reports its stored state.
type rdsSnapshot struct {
	Instances          json.RawMessage `json:"instances,omitempty"`
	Clusters           json.RawMessage `json:"clusters,omitempty"`
	Snapshots          json.RawMessage `json:"snapshots,omitempty"`
	ClusterSnapshots   json.RawMessage `json:"clusterSnapshots,omitempty"`
	SubnetGroups       json.RawMessage `json:"subnetGroups,omitempty"`
	ParamGroups        json.RawMessage `json:"paramGroups,omitempty"`
	ClusterParamGroups json.RawMessage `json:"clusterParamGroups,omitempty"`
	OptionGroups       json.RawMessage `json:"optionGroups,omitempty"`
	Proxies            json.RawMessage `json:"proxies,omitempty"`
	EventSubs          json.RawMessage `json:"eventSubs,omitempty"`
	ClusterEndpoints   json.RawMessage `json:"clusterEndpoints,omitempty"`
	GlobalClusters     json.RawMessage `json:"globalClusters,omitempty"`

	ClusterCreds    map[string]clusterCredSnapshot     `json:"clusterCreds,omitempty"`
	GroupTags       map[string]map[string]string       `json:"groupTags,omitempty"`
	RootPasswords   map[string]string                  `json:"rootPasswords,omitempty"`
	EngineDBNames   map[string]string                  `json:"engineDbNames,omitempty"`
	PendingModSched map[string]pendingModEntry         `json:"pendingModSchedule,omitempty"`
	PendingMaint    map[string]pendingMaintenanceEntry `json:"pendingMaint,omitempty"`
	Events          []eventRecord                      `json:"events,omitempty"`
}

// clusterCredSnapshot is the exported form of clusterCred (whose fields are
// unexported and invisible to json.Marshal).
type clusterCredSnapshot struct {
	User string `json:"user,omitempty"`
	Pass string `json:"pass,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. RDS holds no bulk
// object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap rdsSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	// The maps are captured by reference, so mu is held until they are encoded.
	m.mu.RLock()
	defer m.mu.RUnlock()

	m.snapshotScalarStateLocked(&snap)

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *rdsSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Instances, m.instances.Snapshot},
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.Snapshots, m.snapshots.Snapshot},
		{&snap.ClusterSnapshots, m.clusterSnapshots.Snapshot},
		{&snap.SubnetGroups, m.subnetGroups.Snapshot},
		{&snap.ParamGroups, m.paramGroups.Snapshot},
		{&snap.ClusterParamGroups, m.clusterParamGroups.Snapshot},
		{&snap.OptionGroups, m.optionGroups.Snapshot},
		{&snap.Proxies, m.proxies.Snapshot},
		{&snap.EventSubs, m.eventSubs.Snapshot},
		{&snap.ClusterEndpoints, m.clusterEndpoints.Snapshot},
		{&snap.GlobalClusters, m.globalClusters.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("rds: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// snapshotScalarStateLocked captures the mu-guarded maps that live beside the stores.
func (m *Mock) snapshotScalarStateLocked(snap *rdsSnapshot) {
	if len(m.clusterCreds) > 0 {
		creds := make(map[string]clusterCredSnapshot, len(m.clusterCreds))
		for id, c := range m.clusterCreds {
			creds[id] = clusterCredSnapshot{User: c.user, Pass: c.pass}
		}

		snap.ClusterCreds = creds
	}

	snap.GroupTags = m.groupTags
	snap.RootPasswords = m.rootPasswords
	snap.EngineDBNames = m.engineDBNames

	m.snapshotPendingStateLocked(snap)

	m.events.mu.Lock()
	snap.Events = append([]eventRecord(nil), m.events.log...)
	m.events.mu.Unlock()
}

func (m *Mock) snapshotPendingStateLocked(snap *rdsSnapshot) {
	if len(m.pendingModSchedule) > 0 {
		pms := make(map[string]pendingModEntry, len(m.pendingModSchedule))

		for k, v := range m.pendingModSchedule {
			if v != nil {
				pms[k] = *v
			}
		}

		snap.PendingModSched = pms
	}

	if len(m.pendingMaint) > 0 {
		pm := make(map[string]pendingMaintenanceEntry, len(m.pendingMaint))

		for k, v := range m.pendingMaint {
			if v != nil {
				pm[k] = *v
			}
		}

		snap.PendingMaint = pm
	}
}

// Restore rebuilds the mock's state under the original identities: every
// instance/cluster/snapshot id (and the id-string cross-references records hold)
// is preserved, so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap rdsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("rds: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.restoreScalarState(&snap)

	return nil
}

func (m *Mock) restoreStores(snap *rdsSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Instances, m.instances.LoadSnapshot},
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.Snapshots, m.snapshots.LoadSnapshot},
		{snap.ClusterSnapshots, m.clusterSnapshots.LoadSnapshot},
		{snap.SubnetGroups, m.subnetGroups.LoadSnapshot},
		{snap.ParamGroups, m.paramGroups.LoadSnapshot},
		{snap.ClusterParamGroups, m.clusterParamGroups.LoadSnapshot},
		{snap.OptionGroups, m.optionGroups.LoadSnapshot},
		{snap.Proxies, m.proxies.LoadSnapshot},
		{snap.EventSubs, m.eventSubs.LoadSnapshot},
		{snap.ClusterEndpoints, m.clusterEndpoints.LoadSnapshot},
		{snap.GlobalClusters, m.globalClusters.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("rds: restore store: %w", err)
		}
	}

	return nil
}

// restoreScalarState reinstates the mu-guarded maps, leaving unset ones at their
// New() defaults.
func (m *Mock) restoreScalarState(snap *rdsSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.ClusterCreds) > 0 {
		creds := make(map[string]clusterCred, len(snap.ClusterCreds))
		for id, c := range snap.ClusterCreds {
			creds[id] = clusterCred{user: c.User, pass: c.Pass}
		}

		m.clusterCreds = creds
	}

	if snap.GroupTags != nil {
		m.groupTags = snap.GroupTags
	}

	if snap.RootPasswords != nil {
		m.rootPasswords = snap.RootPasswords
	}

	if snap.EngineDBNames != nil {
		m.engineDBNames = snap.EngineDBNames
	}

	m.restorePendingStateLocked(snap)

	if snap.Events != nil {
		m.events.mu.Lock()
		m.events.log = append([]eventRecord(nil), snap.Events...)
		m.events.mu.Unlock()
	}
}

func (m *Mock) restorePendingStateLocked(snap *rdsSnapshot) {
	if snap.PendingModSched != nil {
		pms := make(map[string]*pendingModEntry, len(snap.PendingModSched))

		for k := range snap.PendingModSched {
			entry := snap.PendingModSched[k]
			pms[k] = &entry
		}

		m.pendingModSchedule = pms
	} else {
		m.pendingModSchedule = map[string]*pendingModEntry{}
	}

	if snap.PendingMaint != nil {
		pm := make(map[string]*pendingMaintenanceEntry, len(snap.PendingMaint))

		for k := range snap.PendingMaint {
			entry := snap.PendingMaint[k]
			pm[k] = &entry
		}

		m.pendingMaint = pm
	} else {
		m.pendingMaint = map[string]*pendingMaintenanceEntry{}
	}
}

// ReconcileEngines gives every instance an empty real database with the master
// password it had. The members of an Aurora cluster share the one of the
// cluster, and a read replica uses the one of its source.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.DatabaseEngine == nil {
		return nil
	}

	return errors.Join(
		reconcile.Each("DB cluster", m.clusters.Keys(), func(id string) error { return m.reconcileCluster(ctx, id) }),
		reconcile.Each("DB instance", m.instances.Keys(), func(id string) error { return m.reconcileInstance(ctx, id) }),
	)
}

func (m *Mock) reconcileCluster(ctx context.Context, id string) error {
	release := m.engineOps.HoldKeys(ctx, clusterOp(id))
	defer release()

	m.mu.RLock()
	cluster, ok := m.clusters.Get(id)
	creds := m.clusterCreds[id]
	m.mu.RUnlock()

	if !ok || !m.sourceEngineBacked(cluster.Engine) {
		return nil
	}

	shared := rdsdriver.Instance{ID: id, Engine: cluster.Engine, DBName: id, MasterUsername: creds.user}
	if err := dbengine.Reprovision(ctx, m.opts.DatabaseEngine, &shared, creds.pass); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if cluster, ok = m.clusters.Get(id); !ok {
		return nil
	}

	cluster.Endpoint, cluster.ReaderEndpoint, cluster.Port = shared.Endpoint, shared.Endpoint, shared.Port
	m.clusters.Set(id, cluster)

	for _, member := range cluster.Members {
		m.moveInstanceLocked(member, shared.Endpoint, shared.Port)
	}

	return nil
}

func (m *Mock) reconcileInstance(ctx context.Context, id string) error {
	release := m.engineOps.HoldKeys(ctx, instanceOp(id))
	defer release()

	m.mu.RLock()
	inst, ok := m.instances.Get(id)
	password := m.rootPasswords[id]
	inst.DBName = cmp.Or(m.engineDBNames[id], inst.DBName)
	m.mu.RUnlock()

	if !ok || inst.ClusterID != "" || inst.ReadReplicaSource != "" || !m.sourceEngineBacked(inst.Engine) {
		return nil
	}

	if err := dbengine.Reprovision(ctx, m.opts.DatabaseEngine, &inst, password); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.moveInstanceLocked(id, inst.Endpoint, inst.Port)

	return nil
}

// moveInstanceLocked points an instance and its read replicas at the real
// database behind them. The caller holds m.mu.
func (m *Mock) moveInstanceLocked(id, endpoint string, port int) {
	inst, ok := m.instances.Get(id)
	if !ok {
		return
	}

	inst.Endpoint, inst.Port = endpoint, port
	m.instances.Set(id, inst)

	for _, replica := range inst.ReadReplicaTargets {
		m.moveInstanceLocked(replica, endpoint, port)
	}
}
