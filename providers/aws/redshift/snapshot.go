package redshift

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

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

	Logging          json.RawMessage `json:"logging,omitempty"`
	SecurityGroups   json.RawMessage `json:"clusterSecurityGroups,omitempty"`
	ReservedNodes    json.RawMessage `json:"reservedNodes,omitempty"`
	ScheduledActions json.RawMessage `json:"scheduledActions,omitempty"`
	Events           []Event         `json:"events,omitempty"`

	TagsByARN map[string]map[string]string `json:"tagsByArn,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused. Redshift is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	var snap redshiftSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	m.events.mu.Lock()
	snap.Events = slices.Clone(m.events.log)
	m.events.mu.Unlock()

	m.mu.RLock()

	snap.TagsByARN = make(map[string]map[string]string, len(m.tagsByARN))
	for arn, tags := range m.tagsByARN {
		snap.TagsByARN[arn] = copyTags(tags)
	}
	m.mu.RUnlock()

	return json.Marshal(snap)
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
		{&snap.Logging, m.logging.Snapshot},
		{&snap.SecurityGroups, m.securityGroups.Snapshot},
		{&snap.ReservedNodes, m.reservedNodes.Snapshot},
		{&snap.ScheduledActions, m.scheduledActions.Snapshot},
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
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap redshiftSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("redshift: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.mu.Lock()

	m.tagsByARN = snap.TagsByARN
	if m.tagsByARN == nil {
		m.tagsByARN = make(map[string]map[string]string)
	}

	m.moveRowTagsLocked()
	m.upgradeRowsLocked()
	m.mu.Unlock()

	m.events.mu.Lock()
	m.events.log = snap.Events
	m.events.pending = nil
	m.events.mu.Unlock()

	return nil
}

// upgradeRowsLocked brings rows from older snapshots up to date: cluster
// snapshot ARNs that did not name the cluster, with their tags, and clusters
// stored as stopped, a state Redshift does not have. The caller holds m.mu.
func (m *Mock) upgradeRowsLocked() {
	snaps := m.clusterSnapshots.All()
	for id := range snaps {
		s := snaps[id]
		if !strings.HasSuffix(s.ARN, ":snapshot:"+s.ID) {
			continue
		}

		oldARN := s.ARN
		s.ARN = strings.TrimSuffix(oldARN, s.ID) + s.ClusterID + "/" + s.ID
		m.clusterSnapshots.Set(id, s)

		if tags, ok := m.tagsByARN[oldARN]; ok {
			delete(m.tagsByARN, oldARN)
			m.tagsByARN[s.ARN] = tags
		}
	}

	clusters := m.clusters.All()
	for id := range clusters {
		c := clusters[id]
		if c.State == rdbdriver.StateStopped {
			c.State = clusterStatePaused
			m.clusters.Set(id, c)
		}
	}
}

// moveRowTagsLocked moves tags that older snapshots kept on cluster and
// snapshot rows into the ARN-keyed store. Store entries win. The caller holds
// m.mu.
func (m *Mock) moveRowTagsLocked() {
	clusters := m.clusters.All()
	for id := range clusters {
		c := clusters[id]
		if len(c.Tags) == 0 {
			continue
		}

		if _, ok := m.tagsByARN[c.ARN]; !ok {
			m.setTagsLocked(c.ARN, c.Tags)
		}

		c.Tags = nil
		m.clusters.Set(id, c)
	}

	snaps := m.clusterSnapshots.All()
	for id := range snaps {
		s := snaps[id]
		if len(s.Tags) == 0 {
			continue
		}

		if _, ok := m.tagsByARN[s.ARN]; !ok {
			m.setTagsLocked(s.ARN, s.Tags)
		}

		s.Tags = nil
		m.clusterSnapshots.Set(id, s)
	}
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
		{snap.Logging, m.logging.LoadSnapshot},
		{snap.SecurityGroups, m.securityGroups.LoadSnapshot},
		{snap.ReservedNodes, m.reservedNodes.LoadSnapshot},
		{snap.ScheduledActions, m.scheduledActions.LoadSnapshot},
	}

	// Stores an older snapshot does not have start out empty, or for security
	// groups with only the default group.
	m.logging.Clear()
	m.reservedNodes.Clear()
	m.scheduledActions.Clear()
	m.securityGroups.Clear()
	m.securityGroups.Set(defaultSecurityGroup, defaultGroup())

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
