package servicenetworking

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// Connect stores the connection of a network, created or replaced.
//
//cloudemu:operation lro
func (m *Mock) Connect(_ context.Context, cfg driver.ConnectionConfig) (*driver.Connection, error) {
	return m.put(cfg), nil
}

// UpdateConnection replaces the connection of a network, or creates it.
//
//cloudemu:operation lro
func (m *Mock) UpdateConnection(_ context.Context, cfg driver.ConnectionConfig) (*driver.Connection, error) {
	return m.put(cfg), nil
}

func (m *Mock) put(cfg driver.ConnectionConfig) *driver.Connection {
	stored := driver.Connection{
		Network:               cfg.Network,
		Peering:               driver.PeeringName,
		ReservedPeeringRanges: slices.Clone(cfg.ReservedPeeringRanges),
		Service:               "services/" + cfg.Service,
	}
	m.connections.Set(cfg.Network, stored)

	out := stored.Clone()

	return &out
}

// DeleteConnection removes the connection of network; a missing one is not an
// error.
//
//cloudemu:operation lro
func (m *Mock) DeleteConnection(_ context.Context, network string) error {
	m.connections.Delete(network)

	return nil
}

// ListConnections returns the connection of network, or every connection for
// driver.AllNetworks, sorted by network.
func (m *Mock) ListConnections(_ context.Context, network string) ([]driver.Connection, error) {
	if network == driver.AllNetworks {
		conns := m.connections.SortedValues()
		for i := range conns {
			conns[i] = conns[i].Clone()
		}

		return conns, nil
	}

	c, ok := m.connections.Get(network)
	if !ok {
		return []driver.Connection{}, nil
	}

	return []driver.Connection{c.Clone()}, nil
}
