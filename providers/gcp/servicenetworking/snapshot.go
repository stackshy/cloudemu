package servicenetworking

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type serviceNetworkingSnapshot struct {
	Connections map[string]json.RawMessage `json:"connections,omitempty"`
}

// Snapshot captures every connection. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := serviceNetworkingSnapshot{Connections: make(map[string]json.RawMessage, len(m.connections))}
	for n, c := range m.connections {
		snap.Connections[n] = slices.Clone(c)
	}

	return snapshot.Encoded(snap)
}

// Restore replaces the connections with the snapshot's.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap serviceNetworkingSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("servicenetworking: parse snapshot: %w", err)
	}

	conns := make(map[string]json.RawMessage, len(snap.Connections))
	for n, c := range snap.Connections {
		conns[n] = slices.Clone(c)
	}

	m.mu.Lock()
	m.connections = conns
	m.mu.Unlock()

	return nil
}
