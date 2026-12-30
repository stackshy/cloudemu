package mongocluster

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/mongocluster/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// snapshotState is the on-disk shape: the cluster store keyed by its (lowercased)
// resource id, and the firewall rules keyed by cluster id plus rule name.
type snapshotState struct {
	Clusters      json.RawMessage                `json:"clusters,omitempty"`
	FirewallRules map[string]driver.FirewallRule `json:"firewallRules,omitempty"`
}

// Snapshot captures every mongo cluster. IncludeBodies is unused: these
// resources hold no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	clusters, err := m.clusters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("mongocluster: snapshot clusters: %w", err)
	}

	data, err := snapshot.Encoded(snapshotState{Clusters: clusters, FirewallRules: maps.Clone(m.firewall)})
	if err != nil {
		return nil, fmt.Errorf("mongocluster: marshal snapshot: %w", err)
	}

	return data, nil
}

// Restore rebuilds every mongo cluster under its original id.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(seg.State) == 0 {
		return nil
	}

	var state snapshotState
	if err := json.Unmarshal(seg.State, &state); err != nil {
		return fmt.Errorf("mongocluster: unmarshal snapshot: %w", err)
	}

	if len(state.Clusters) > 0 {
		if err := m.clusters.LoadSnapshot(state.Clusters); err != nil {
			return fmt.Errorf("mongocluster: restore clusters: %w", err)
		}
	}

	m.firewall = make(map[string]driver.FirewallRule, len(state.FirewallRules))
	maps.Copy(m.firewall, state.FirewallRules)

	return nil
}
