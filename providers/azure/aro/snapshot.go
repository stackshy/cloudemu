package aro

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// aroSnapshot is the full serialized state of the ARO mock. The cluster store
// round-trips through the generic memstore helper keyed by
// "{subscription}/{rg}/{name}". k8sUIDs (cluster key -> registered data-plane
// UID) is captured so a restored cluster keeps its data-plane identity. The
// mutex and the wired options/k8sAPI (a live data-plane server pointer) are
// intentionally not serialized.
type aroSnapshot struct {
	Clusters json.RawMessage   `json:"clusters,omitempty"`
	K8sUIDs  map[string]string `json:"k8sUids,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// ARO holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap aroSnapshot

	clusters, err := m.clusters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("aro: snapshot clusters: %w", err)
	}

	snap.Clusters = clusters

	m.mu.RLock()
	if len(m.k8sUIDs) > 0 {
		snap.K8sUIDs = maps.Clone(m.k8sUIDs)
	}
	m.mu.RUnlock()

	return snapshot.Encoded(snap)
}

// Restore rebuilds the cluster store under its original keys and reinstates
// the data-plane UID map.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap aroSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("aro: parse snapshot: %w", err)
	}

	if len(snap.Clusters) > 0 {
		if err := m.clusters.LoadSnapshot(snap.Clusters); err != nil {
			return fmt.Errorf("aro: restore clusters: %w", err)
		}
	}

	if len(snap.K8sUIDs) > 0 {
		m.mu.Lock()
		maps.Copy(m.k8sUIDs, snap.K8sUIDs)
		m.mu.Unlock()
	}

	return nil
}
