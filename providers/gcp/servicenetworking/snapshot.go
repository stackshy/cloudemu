package servicenetworking

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// serviceNetworkingSnapshot maps "{service}/{network}" to a connection.
// Snapshots of earlier versions use the network alone as the key and hold the
// document the client sent.
type serviceNetworkingSnapshot struct {
	Connections map[string]json.RawMessage `json:"connections,omitempty"`
}

// Snapshot captures every connection. includeAssets is unused.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := serviceNetworkingSnapshot{Connections: make(map[string]json.RawMessage, len(m.connections))}

	for key, c := range m.connections {
		raw, err := json.Marshal(c)
		if err != nil {
			return nil, fmt.Errorf("servicenetworking: save connection: %w", err)
		}

		snap.Connections[key.service+"/"+key.network] = raw
	}

	return json.Marshal(snap)
}

// Restore replaces the connections with the snapshot's. It takes the service
// and network from each record, so it reads the snapshots of earlier versions
// too. Those versions stored any JSON a client sent; a document that is not a
// connection is skipped, because no request can address it.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap serviceNetworkingSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("servicenetworking: parse snapshot: %w", err)
	}

	conns := make(map[connectionKey]Connection, len(snap.Connections))

	for key, raw := range snap.Connections {
		var c Connection
		if json.Unmarshal(raw, &c) != nil || c.Service == "" {
			continue
		}

		if c.Network == "" {
			// An earlier version kept a network named only in the query
			// string as the key, not in the document.
			c.Network = key
		}

		c.Peering = PeeringName
		conns[connectionKey{service: c.Service, network: c.Network}] = c
	}

	m.mu.Lock()
	m.connections = conns
	m.mu.Unlock()

	return nil
}
