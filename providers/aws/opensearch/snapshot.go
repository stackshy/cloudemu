package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// opensearchSnapshot is the full serialized state of the AWS OpenSearch mock. The
// domains store holds an unexported *domainData (whose fields, status, config,
// tags, dataSrcs, are all unexported and invisible to json.Marshal), so it is
// promoted to an exported domainSnapshot keyed by domain name. Every other store
// holds a fully-exported *driver pointer type (or a plain string for the
// name-claim stores pkgNames/appNames), so each round-trips through the generic
// memstore helper under its exact key: preserving the composite keys used by
// pkgAssoc ("packageID|domainName") so cross-references survive. The mu-guarded
// defaultAppSet (application id -> raw default config) is captured beside the
// stores. The per-domain mutex and the wired opts are intentionally not
// serialized.
type opensearchSnapshot struct {
	Domains  map[string]*domainSnapshot `json:"domains,omitempty"`
	Packages json.RawMessage            `json:"packages,omitempty"`
	VpcEnds  json.RawMessage            `json:"vpcEnds,omitempty"`
	Inbound  json.RawMessage            `json:"inbound,omitempty"`
	Outbound json.RawMessage            `json:"outbound,omitempty"`
	Apps     json.RawMessage            `json:"apps,omitempty"`
	DQData   json.RawMessage            `json:"dqDataSrcs,omitempty"`
	Reserved json.RawMessage            `json:"reserved,omitempty"`
	PkgAssoc json.RawMessage            `json:"pkgAssoc,omitempty"`
	PkgNames json.RawMessage            `json:"pkgNames,omitempty"`
	AppNames json.RawMessage            `json:"appNames,omitempty"`

	DefaultAppSet map[string]json.RawMessage `json:"defaultAppSet,omitempty"`
}

// domainSnapshot is the exported form of domainData (all fields unexported). The
// per-domain mutex is transient and not carried.
type domainSnapshot struct {
	Status   driver.DomainStatus          `json:"status"`
	Config   driver.DomainConfig          `json:"config"`
	Tags     map[string]string            `json:"tags,omitempty"`
	DataSrcs map[string]driver.DataSource `json:"dataSrcs,omitempty"`
	ReadyAt  time.Time                    `json:"readyAt,omitzero"`
	DeleteAt time.Time                    `json:"deleteAt,omitzero"`
	// Cluster is the domain's indexes and documents. Snapshots written before
	// the data plane existed do not have it and restore an empty cluster.
	Cluster json.RawMessage `json:"cluster,omitempty"`
}

// Snapshot captures the mock's entire state as JSON, the documents of every
// domain included. includeAssets is unused: documents are the service's state,
// not bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	domains, err := m.snapshotDomains()
	if err != nil {
		return nil, err
	}

	snap := opensearchSnapshot{Domains: domains}
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	m.defaultAppMu.RLock()
	snap.DefaultAppSet = m.defaultAppSet
	m.defaultAppMu.RUnlock()

	return json.Marshal(snap)
}

func (m *Mock) snapshotDomains() (map[string]*domainSnapshot, error) {
	if m.domains.Len() == 0 {
		return nil, nil
	}

	out := make(map[string]*domainSnapshot, m.domains.Len())

	for name, dd := range m.domains.All() {
		cluster, err := dd.cluster.Snapshot()
		if err != nil {
			return nil, fmt.Errorf("opensearch: snapshot domain %s: %w", name, err)
		}

		dd.mu.RLock()
		out[name] = &domainSnapshot{
			Status: snapshotStatus(dd.status), Config: snapshotConfig(dd.config), Tags: copyTags(dd.tags),
			DataSrcs: maps.Clone(dd.dataSrcs), ReadyAt: dd.readyAt, DeleteAt: dd.deleteAt, Cluster: cluster,
		}
		dd.mu.RUnlock()
	}

	return out, nil
}

func (m *Mock) snapshotStores(snap *opensearchSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Packages, m.packages.Snapshot},
		{&snap.VpcEnds, m.vpcEnds.Snapshot},
		{&snap.Inbound, m.inbound.Snapshot},
		{&snap.Outbound, m.outbound.Snapshot},
		{&snap.Apps, m.apps.Snapshot},
		{&snap.DQData, m.dqDataSrcs.Snapshot},
		{&snap.Reserved, m.reserved.Snapshot},
		{&snap.PkgAssoc, m.pkgAssoc.Snapshot},
		{&snap.PkgNames, m.pkgNames.Snapshot},
		{&snap.AppNames, m.appNames.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("opensearch: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: every domain
// name, package/application id, and connection id (and the id cross-references
// records hold) is preserved, so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap opensearchSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("opensearch: parse snapshot: %w", err)
	}

	if err := m.restoreDomains(snap.Domains); err != nil {
		return err
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.defaultAppMu.Lock()
	if snap.DefaultAppSet != nil {
		m.defaultAppSet = snap.DefaultAppSet
	}
	m.defaultAppMu.Unlock()

	return nil
}

func (m *Mock) restoreDomains(domains map[string]*domainSnapshot) error {
	for name, ds := range domains {
		dd := &domainData{
			status: ds.Status, config: ds.Config, tags: ds.Tags, dataSrcs: ds.DataSrcs,
			readyAt: ds.ReadyAt, deleteAt: ds.DeleteAt, cluster: searchengine.New(m.opts.Clock),
		}
		if dd.dataSrcs == nil {
			dd.dataSrcs = map[string]driver.DataSource{}
		}

		if len(ds.Cluster) > 0 {
			if err := dd.cluster.Restore(ds.Cluster); err != nil {
				return fmt.Errorf("opensearch: restore domain %s: %w", name, err)
			}
		}

		m.domains.Set(name, dd)
	}

	return nil
}

func (m *Mock) restoreStores(snap *opensearchSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Packages, m.packages.LoadSnapshot},
		{snap.VpcEnds, m.vpcEnds.LoadSnapshot},
		{snap.Inbound, m.inbound.LoadSnapshot},
		{snap.Outbound, m.outbound.LoadSnapshot},
		{snap.Apps, m.apps.LoadSnapshot},
		{snap.DQData, m.dqDataSrcs.LoadSnapshot},
		{snap.Reserved, m.reserved.LoadSnapshot},
		{snap.PkgAssoc, m.pkgAssoc.LoadSnapshot},
		{snap.PkgNames, m.pkgNames.LoadSnapshot},
		{snap.AppNames, m.appNames.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("opensearch: restore store: %w", err)
		}
	}

	return nil
}
