package servicenetworking

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

type serviceNetworkingSnapshot struct {
	Connections map[string]driver.Connection `json:"connections,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every connection. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	return snapshot.Encoded(serviceNetworkingSnapshot{Connections: m.connections.All()})
}

// Restore replaces the connections with the snapshot's.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap serviceNetworkingSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("servicenetworking: parse snapshot: %w", err)
	}

	m.connections.Clear()

	for _, k := range slices.Sorted(maps.Keys(snap.Connections)) {
		c := snap.Connections[k]
		if name, err := networkName(c.Network); err == nil {
			c.Network = name
		}

		m.connections.Set(connectionKey(c.Network, c.Service), c)
	}

	return nil
}
