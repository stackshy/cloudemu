// Package servicenetworking is the in-memory backend for GCP Service
// Networking private services access connections. A connection is a record
// per service and consumer network; the peering it stands for is not modeled,
// because nothing in the emulator routes packets. The provider owns the
// records, so they are saved with the GCP provider.
package servicenetworking

import (
	"cmp"
	"slices"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// PeeringName is the VPC peering every Service Networking connection reports.
// It does not depend on the service: Terraform deletes a connection of any
// service under this name.
const PeeringName = "servicenetworking-googleapis-com"

const (
	// AllNetworks addresses the connections of every network in List.
	AllNetworks = "-"
	// AllServices addresses the connections of every service in List.
	AllServices = "services/-"
	// anyPeering in a connection name stands for the peering of the network
	// the request names. gcloud and Terraform send it.
	anyPeering = "-"
)

// Connection is a private connection between a consumer network and a service.
type Connection struct {
	// Network is the consumer's VPC network.
	Network string `json:"network"`
	// Peering and Service are output only: the backend sets them.
	Peering string `json:"peering"`
	// ReservedPeeringRanges names the allocated IP ranges of the connection.
	ReservedPeeringRanges []string `json:"reservedPeeringRanges,omitempty"`
	Service               string   `json:"service"`
}

func (c Connection) clone() Connection {
	c.ReservedPeeringRanges = slices.Clone(c.ReservedPeeringRanges)
	return c
}

// connectionKey identifies a connection: a service has at most one per network.
type connectionKey struct {
	service, network string
}

// Mock holds the connections.
type Mock struct {
	mu          sync.RWMutex
	connections map[connectionKey]Connection
}

// New returns an empty Service Networking backend.
func New() *Mock {
	return &Mock{connections: map[connectionKey]Connection{}}
}

// Connect stores the connection of network to service ("services/{service}"),
// created or replaced.
func (m *Mock) Connect(service, network string, ranges []string) (Connection, error) {
	if service == AllServices {
		return Connection{}, cerrors.Newf(cerrors.InvalidArgument, "invalid parent %q: name one service", service)
	}

	if err := validateNetwork(network); err != nil {
		return Connection{}, err
	}

	if err := validateRanges(ranges); err != nil {
		return Connection{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := connectionKey{service: service, network: network}

	c := Connection{Network: network, Peering: PeeringName, ReservedPeeringRanges: slices.Clone(ranges), Service: service}
	m.connections[key] = c

	return c.clone(), nil
}

// Disconnect removes the connection of service, peering and network.
func (m *Mock) Disconnect(service, peering, network string) error {
	if err := validateNetwork(network); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key, err := m.find(service, peering, network)
	if err != nil {
		return err
	}

	delete(m.connections, key)

	return nil
}

// List returns the connections of service, or of every service for
// AllServices, on network, or on every network for AllNetworks. They are
// sorted by network, then service.
func (m *Mock) List(service, network string) []Connection {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]Connection, 0, len(m.connections))

	for key, c := range m.connections {
		if (service == AllServices || service == key.service) && (network == AllNetworks || network == key.network) {
			out = append(out, c.clone())
		}
	}

	slices.SortFunc(out, func(a, b Connection) int {
		return cmp.Or(cmp.Compare(a.Network, b.Network), cmp.Compare(a.Service, b.Service))
	})

	return out
}

// find returns the key of the connection a name and network address. An empty
// peering addresses it like anyPeering. The caller holds m.mu.
func (m *Mock) find(service, peering, network string) (connectionKey, error) {
	key := connectionKey{service: service, network: network}

	_, ok := m.connections[key]
	if !ok || (peering != "" && peering != anyPeering && peering != PeeringName) {
		return connectionKey{}, cerrors.Newf(cerrors.NotFound,
			"connection %s/connections/%s not found for network %s", service, peering, network)
	}

	return key, nil
}

func validateNetwork(network string) error {
	if network == "" || network == AllNetworks {
		return cerrors.New(cerrors.InvalidArgument,
			"network is required, in the format projects/{project}/global/networks/{network}")
	}

	return nil
}

func validateRanges(ranges []string) error {
	if slices.Contains(ranges, "") {
		return cerrors.New(cerrors.InvalidArgument, "reservedPeeringRanges must not contain an empty range name")
	}

	return nil
}
