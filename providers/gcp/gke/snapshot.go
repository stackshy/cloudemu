package gke

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// gkeSnapshot is the full serialized state of the GKE mock. Every stored value
// type (Cluster/NodePool) is fully exported, so the stores round-trip
// through the generic memstore helper keyed by their ids (node pools keyed
// "cluster/nodePool"); k8sUIDs preserves the UID each cluster registered with the
// shared Kubernetes data plane. The operations are records of
// providers/operations. The wired *config.Options, monitoring backend,
// and *kubernetes.APIServer are intentionally not serialized.
type gkeSnapshot struct {
	Clusters  json.RawMessage   `json:"clusters,omitempty"`
	NodePools json.RawMessage   `json:"nodePools,omitempty"`
	K8sUIDs   map[string]string `json:"k8sUids,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// GKE holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap gkeSnapshot

	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	m.mu.RLock()
	snap.K8sUIDs = m.k8sUIDs
	m.mu.RUnlock()

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *gkeSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.NodePools, m.nodePools.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("gke: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: cluster and
// node-pool ids (and the "cluster/nodePool" keys) are preserved so a restored
// node pool still resolves to its cluster.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap gkeSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("gke: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.mu.Lock()
	if snap.K8sUIDs != nil {
		m.k8sUIDs = snap.K8sUIDs
	}
	m.mu.Unlock()

	return nil
}

func (m *Mock) restoreStores(snap *gkeSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.NodePools, m.nodePools.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("gke: restore store: %w", err)
		}
	}

	m.fillVersions()

	return nil
}

// fillVersions gives a cluster of an old snapshot, which has no versions, the
// default ones.
func (m *Mock) fillVersions() {
	for _, key := range m.clusters.Keys() {
		m.clusters.Update(key, func(c gkedriver.Cluster) gkedriver.Cluster {
			c.MasterVersion, c.NodeVersion = masterOrStub(c.MasterVersion), masterOrStub(c.NodeVersion)

			return c
		})
	}
}
