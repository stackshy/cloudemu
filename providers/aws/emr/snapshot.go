package emr

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// emrSnapshot is the full serialized state of the AWS EMR mock. The cluster
// and security-configuration stores hold fully-exported driver types so they
// round-trip through memstore. The creation-order slices and monotonic ID
// counter are captured alongside; the instance-group index is rebuilt from
// restored clusters on Restore.
type emrSnapshot struct {
	Clusters  json.RawMessage `json:"clusters,omitempty"`
	SecConfig json.RawMessage `json:"secConfig,omitempty"`
	Order     []string        `json:"order,omitempty"`
	SecOrder  []string        `json:"secOrder,omitempty"`
	NextID    int64           `json:"nextId,omitempty"`

	BlockPublicAccess *driver.BlockPublicAccess      `json:"blockPublicAccess,omitempty"`
	Studios           []*driver.Studio               `json:"studios,omitempty"`
	SessionMappings   []*driver.StudioSessionMapping `json:"sessionMappings,omitempty"`
	Notebooks         []*driver.NotebookExecution    `json:"notebooks,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused
// because EMR holds control-plane metadata only.
func (s *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	clusters, err := s.clusters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("emr: snapshot clusters: %w", err)
	}

	secConfig, err := s.secConfig.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("emr: snapshot security configurations: %w", err)
	}

	snap := emrSnapshot{
		Clusters:  clusters,
		SecConfig: secConfig,
		Order:     slices.Clone(s.order),
		SecOrder:  slices.Clone(s.secOrder),
		NextID:    s.nextID,

		BlockPublicAccess: s.blockPublicAccess,
		Studios:           s.studios,
		SessionMappings:   s.sessionMappings,
		Notebooks:         s.notebooks,
	}

	return json.Marshal(snap)
}

// Restore rebuilds the mock's state under the original cluster, step, instance
// group, and security-configuration identities.
func (s *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap emrSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("emr: parse snapshot: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.clusters.Clear()
	s.groups.Clear()
	s.secConfig.Clear()

	if len(snap.Clusters) > 0 {
		if err := s.clusters.LoadSnapshot(snap.Clusters); err != nil {
			return fmt.Errorf("emr: restore clusters: %w", err)
		}
	}

	if len(snap.SecConfig) > 0 {
		if err := s.secConfig.LoadSnapshot(snap.SecConfig); err != nil {
			return fmt.Errorf("emr: restore security configurations: %w", err)
		}
	}

	for _, c := range s.clusters.All() {
		if c == nil {
			continue
		}

		upgradeCluster(c)

		for _, g := range c.InstanceGroups {
			s.groups.Set(g.ID, copyGroup(g))
		}
	}

	s.order = slices.Clone(snap.Order)
	s.secOrder = slices.Clone(snap.SecOrder)
	s.nextID = snap.NextID
	s.studios = snap.Studios
	s.sessionMappings = snap.SessionMappings
	s.notebooks = snap.Notebooks
	s.outbox = nil

	s.blockPublicAccess = snap.BlockPublicAccess
	if s.blockPublicAccess == nil {
		s.blockPublicAccess = s.defaultBlockPublicAccess()
	}

	s.sampleMu.Lock()
	clear(s.lastSample)
	s.sampleMu.Unlock()

	return nil
}

// upgradeCluster fills in what snapshots written before the cluster lifecycle
// was modeled lack. Back then steps ended the instant they were submitted, and
// groups and nodes were up from creation and never marked as ended.
func upgradeCluster(c *driver.Cluster) {
	if c.InstanceCollectionType != "" {
		return
	}

	c.InstanceCollectionType = collectionGroup

	for _, st := range c.Steps {
		if st.State == stepCompleted {
			st.Started, st.Ended = copyPointer(&st.Submitted), copyPointer(&st.Submitted)
		}
	}

	for _, g := range c.InstanceGroups {
		g.Ready = copyPointer(&g.Created)

		for _, inst := range g.Instances {
			inst.Ready = copyPointer(&inst.Created)
		}
	}

	if c.End != nil {
		setNodeState(c, nodeTerminated, *c.End)
	}
}
