package databricks

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// databricksSnapshot is the full serialized state of the Databricks mock. Every
// store's value type is fully exported (driver.*), so each round-trips through
// the generic memstore helper, keyed by its resource id (data-plane objects by
// workspace and id, see workspaceKey). The job/run sequence counters are captured so ids minted after a restore do not collide with
// existing ones. The wired *config.Options is intentionally not serialized.
type databricksSnapshot struct {
	Workspaces       json.RawMessage `json:"workspaces,omitempty"`
	Pools            json.RawMessage `json:"pools,omitempty"`
	Clusters         json.RawMessage `json:"clusters,omitempty"`
	Jobs             json.RawMessage `json:"jobs,omitempty"`
	Runs             json.RawMessage `json:"runs,omitempty"`
	Policies         json.RawMessage `json:"policies,omitempty"`
	Libraries        json.RawMessage `json:"libraries,omitempty"`
	Permissions      json.RawMessage `json:"permissions,omitempty"`
	AccessConnectors json.RawMessage `json:"accessConnectors,omitempty"`
	PrivateEndpoints json.RawMessage `json:"privateEndpoints,omitempty"`
	VNetPeerings     json.RawMessage `json:"vnetPeerings,omitempty"`
	UnityCatalog     json.RawMessage `json:"unityCatalog,omitempty"`
	Principals       json.RawMessage `json:"principals,omitempty"`
	Pipelines        json.RawMessage `json:"pipelines,omitempty"`
	Serving          json.RawMessage `json:"serving,omitempty"`
	JobSeq           int64           `json:"jobSeq,omitempty"`
	RunSeq           int64           `json:"runSeq,omitempty"`
	SecretScopes     json.RawMessage `json:"secretScopes,omitempty"`
	Tokens           json.RawMessage `json:"tokens,omitempty"`
	TokenSeq         int64           `json:"tokenSeq,omitempty"`
	GitCredentials   json.RawMessage `json:"gitCredentials,omitempty"`
	GitCredentialSeq int64           `json:"gitCredentialSeq,omitempty"`
	Repos            json.RawMessage `json:"repos,omitempty"`
	RepoSeq          int64           `json:"repoSeq,omitempty"`
	SQLWarehouses    json.RawMessage `json:"sqlWarehouses,omitempty"`
	SQLWarehouseSeq  int64           `json:"sqlWarehouseSeq,omitempty"`

	WorkspaceFiles   map[string]workspaceEntrySnapshot `json:"workspaceFiles,omitempty"`
	WorkspaceFileSeq int64                             `json:"workspaceFileSeq,omitempty"`
	DBFS             map[string]dbfsEntrySnapshot      `json:"dbfs,omitempty"`
	DBFSStreams      map[string]dbfsStreamSnapshot     `json:"dbfsStreams,omitempty"`
	DBFSHandleSeq    int64                             `json:"dbfsHandleSeq,omitempty"`
	ScimSeq          int64                             `json:"scimSeq,omitempty"`
}

// Snapshot captures the mock's entire state. Without IncludeBodies the
// workspace files, the DBFS files and the open uploads keep their paths and
// come back empty.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	var snap databricksSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	snap.JobSeq = m.jobSeq.Load()
	snap.RunSeq = m.runSeq.Load()
	snap.TokenSeq = m.tokenSeq.Load()
	snap.GitCredentialSeq = m.gitCredentialSeq.Load()
	snap.RepoSeq = m.repoSeq.Load()
	snap.SQLWarehouseSeq = m.warehouseSeq.Load()
	snap.ScimSeq = m.scimSeq.Load()

	bodies := &snapshot.Bodies{Options: o}
	m.snapshotFiles(&snap, bodies)

	return bodies.Frozen(snap), nil
}

func (m *Mock) snapshotStores(snap *databricksSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Workspaces, m.workspaces.Snapshot},
		{&snap.Pools, m.pools.Snapshot},
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.Jobs, m.jobs.Snapshot},
		{&snap.Runs, m.runs.Snapshot},
		{&snap.Policies, m.policies.Snapshot},
		{&snap.Libraries, m.libraries.Snapshot},
		{&snap.Permissions, m.permissions.Snapshot},
		{&snap.AccessConnectors, m.accessConnectors.Snapshot},
		{&snap.PrivateEndpoints, m.privateEndpoints.Snapshot},
		{&snap.VNetPeerings, m.vnetPeerings.Snapshot},
		{&snap.SecretScopes, m.secretScopes.Snapshot},
		{&snap.Tokens, m.tokens.Snapshot},
		{&snap.GitCredentials, m.gitCredentials.Snapshot},
		{&snap.Repos, m.repos.Snapshot},
		{&snap.SQLWarehouses, m.warehouses.Snapshot},
		{&snap.UnityCatalog, m.uc.snapshot},
		{&snap.Principals, m.principals.Snapshot},
		{&snap.Pipelines, m.pipelines.Snapshot},
		{&snap.Serving, m.serving.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("databricks: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: every
// workspace/cluster/job id is preserved so cross-references still resolve. A
// snapshot that does not load leaves the state as it was: a scratch mock takes
// it first.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap databricksSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("databricks: parse snapshot: %w", err)
	}

	if err := New(m.opts).load(&snap, seg); err != nil {
		return err
	}

	return m.load(&snap, seg)
}

func (m *Mock) load(snap *databricksSnapshot, seg snapshot.Segment) error {
	if err := m.restoreStores(snap); err != nil {
		return err
	}

	if err := m.restoreFiles(snap, seg); err != nil {
		return fmt.Errorf("databricks: restore files: %w", err)
	}

	m.jobSeq.Store(snap.JobSeq)
	m.runSeq.Store(snap.RunSeq)
	m.tokenSeq.Store(snap.TokenSeq)
	m.gitCredentialSeq.Store(snap.GitCredentialSeq)
	m.repoSeq.Store(snap.RepoSeq)
	m.warehouseSeq.Store(snap.SQLWarehouseSeq)
	m.scimSeq.Store(snap.ScimSeq)

	return nil
}

func (m *Mock) restoreStores(snap *databricksSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Workspaces, m.workspaces.LoadSnapshot},
		{snap.Pools, m.pools.LoadSnapshot},
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.Jobs, m.jobs.LoadSnapshot},
		{snap.Runs, m.runs.LoadSnapshot},
		{snap.Policies, m.policies.LoadSnapshot},
		{snap.Libraries, m.libraries.LoadSnapshot},
		{snap.Permissions, m.permissions.LoadSnapshot},
		{snap.AccessConnectors, m.accessConnectors.LoadSnapshot},
		{snap.PrivateEndpoints, m.privateEndpoints.LoadSnapshot},
		{snap.VNetPeerings, m.vnetPeerings.LoadSnapshot},
		{snap.SecretScopes, m.secretScopes.LoadSnapshot},
		{snap.Tokens, m.tokens.LoadSnapshot},
		{snap.GitCredentials, m.gitCredentials.LoadSnapshot},
		{snap.Repos, m.repos.LoadSnapshot},
		{snap.SQLWarehouses, m.warehouses.LoadSnapshot},
		{snap.UnityCatalog, m.uc.restore},
		{snap.Principals, m.principals.LoadSnapshot},
		{snap.Pipelines, m.pipelines.LoadSnapshot},
		{snap.Serving, m.serving.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("databricks: restore store: %w", err)
		}
	}

	return nil
}
