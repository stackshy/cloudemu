package ocm

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var (
	_ snapshot.Snapshottable = (*Mock)(nil)
	_ snapshot.Validator     = (*Mock)(nil)
)

// ocmSnapshot is the full serialized state of the OCM mock. The cluster store
// round-trips through the generic memstore helper keyed by cluster ID. k8sUIDs
// (cluster ID -> registered data-plane UID) is captured so a restored cluster
// keeps its data-plane identity and a later Delete still tears that data plane
// down. The mutex and the wired options/k8sAPI (a live data-plane server
// pointer) are intentionally not serialized.
type ocmSnapshot struct {
	Clusters      json.RawMessage   `json:"clusters,omitempty"`
	K8sUIDs       map[string]string `json:"k8sUids,omitempty"`
	Tokens        json.RawMessage   `json:"tokens,omitempty"`
	OfflineTokens json.RawMessage   `json:"offlineTokens,omitempty"`
	IDPs          json.RawMessage   `json:"identityProviders,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// OCM holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	clusters, err := m.clusters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("ocm: snapshot clusters: %w", err)
	}

	tokens, err := m.tokens.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("ocm: snapshot tokens: %w", err)
	}

	offline, err := m.offlineTokens.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("ocm: snapshot offline tokens: %w", err)
	}

	idps, err := m.idps.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("ocm: snapshot identity providers: %w", err)
	}

	snap := ocmSnapshot{Clusters: clusters, Tokens: tokens, OfflineTokens: offline, IDPs: idps}
	if len(m.k8sUIDs) > 0 {
		snap.K8sUIDs = maps.Clone(m.k8sUIDs)
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds the cluster store under its original IDs and reinstates the
// data-plane UID map. The data plane itself is restored separately by the
// caller (it is shared by every provider).
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap ocmSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("ocm: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Clusters) > 0 {
		if err := m.clusters.LoadSnapshot(snap.Clusters); err != nil {
			return fmt.Errorf("ocm: restore clusters: %w", err)
		}
	}

	if len(snap.Tokens) > 0 {
		if err := m.tokens.LoadSnapshot(snap.Tokens); err != nil {
			return fmt.Errorf("ocm: restore tokens: %w", err)
		}
	}

	if len(snap.OfflineTokens) > 0 {
		if err := m.offlineTokens.LoadSnapshot(snap.OfflineTokens); err != nil {
			return fmt.Errorf("ocm: restore offline tokens: %w", err)
		}
	}

	if len(snap.IDPs) > 0 {
		if err := m.idps.LoadSnapshot(snap.IDPs); err != nil {
			return fmt.Errorf("ocm: restore identity providers: %w", err)
		}
	}

	maps.Copy(m.k8sUIDs, snap.K8sUIDs)

	return nil
}

// ValidateRestored reports the clusters whose Kubernetes data plane is missing.
//
//cloudemu:nointercept restore validation
func (m *Mock) ValidateRestored(context.Context) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.k8sAPI.CheckClusters("ROSA", m.k8sUIDs)
}
