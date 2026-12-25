// Package servicenetworking is the in-memory backend for GCP Service
// Networking private services access connections. A connection is a record
// per consumer network; the peering it stands for is not modeled, because
// nothing in the emulator routes packets. The provider owns the records, so
// they are saved with the GCP provider.
package servicenetworking

import (
	"encoding/json"
	"maps"
	"slices"
	"sync"
)

// PeeringName is the VPC peering every Service Networking connection reports.
const PeeringName = "servicenetworking-googleapis-com"

// AllNetworks addresses every connection in List.
const AllNetworks = "-"

// Mock holds the connections, keyed by consumer network. A connection is kept
// as the Connection document the client sent, with the output-only fields
// filled in, so every field a client sets reads back unchanged.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu          sync.RWMutex
	connections map[string]json.RawMessage
}

// New returns an empty Service Networking backend.
func New() *Mock {
	return &Mock{connections: map[string]json.RawMessage{}}
}

// Connect stores the connection for network, created or replaced, and returns
// it with service and peering filled in when the document is a JSON object
// that leaves them out.
func (m *Mock) Connect(service, network string, doc json.RawMessage) json.RawMessage {
	stored := withServiceAndPeering(service, doc)

	m.mu.Lock()
	m.connections[network] = slices.Clone(stored)
	m.mu.Unlock()

	return stored
}

// Disconnect removes the connection of network; a missing one is not an error.
func (m *Mock) Disconnect(network string) {
	m.mu.Lock()
	delete(m.connections, network)
	m.mu.Unlock()
}

// List returns the connection of network, or every connection for
// AllNetworks, sorted by network.
func (m *Mock) List(network string) []json.RawMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]json.RawMessage, 0, len(m.connections))

	if network != AllNetworks {
		if c, ok := m.connections[network]; ok {
			out = append(out, slices.Clone(c))
		}

		return out
	}

	for _, n := range slices.Sorted(maps.Keys(m.connections)) {
		out = append(out, slices.Clone(m.connections[n]))
	}

	return out
}

// withServiceAndPeering fills the output-only service and peering fields a
// real Connection carries, leaving the document unchanged when it is not a
// JSON object.
func withServiceAndPeering(service string, doc json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(doc, &fields) != nil || fields == nil {
		return slices.Clone(doc)
	}

	set := func(k, v string) {
		if _, ok := fields[k]; !ok {
			fields[k], _ = json.Marshal(v)
		}
	}

	set("service", "services/"+service)
	set("peering", PeeringName)

	out, err := json.Marshal(fields)
	if err != nil {
		return slices.Clone(doc)
	}

	return out
}
