// Package driver defines the GCP Service Networking contract: the private
// services access connections of a VPC network. It is GCP-only. Connection
// carries the JSON names of the servicenetworking v1 API.
package driver

import "context"

// ServiceNetworking keeps one connection per consumer network, addressed by
// the network's name ("projects/{p}/global/networks/{n}").
//
//cloudemu:primary
type ServiceNetworking interface {
	// Connect peers a network with a service, replacing the network's
	// connection when it has one.
	Connect(ctx context.Context, cfg ConnectionConfig) (*Connection, error)
	// UpdateConnection sets the allocated ranges of a connection. It creates
	// the connection when the network has none.
	UpdateConnection(ctx context.Context, cfg ConnectionConfig) (*Connection, error)
	// DeleteConnection removes the connection of a network. A network without
	// one is not an error.
	DeleteConnection(ctx context.Context, network string) error
	// ListConnections returns the connection of a network, or every connection
	// sorted by network for AllNetworks.
	ListConnections(ctx context.Context, network string) ([]Connection, error)
}

const (
	// AllNetworks addresses every connection in ListConnections.
	AllNetworks = "-"

	// PeeringName is the VPC peering every connection reports.
	PeeringName = "servicenetworking-googleapis-com"

	// OperationService is the Service of a Service Networking operation record.
	OperationService = "servicenetworking"

	// OperationPrefix starts the name of every operation. Cloud Functions polls
	// its operations at the same path, so the prefix tells whose one is.
	OperationPrefix = "operations/sn-"
)

// ConnectionConfig is the input of Connect and UpdateConnection.
type ConnectionConfig struct {
	// Service is the peered service, such as "servicenetworking.googleapis.com".
	Service               string
	Network               string
	ReservedPeeringRanges []string
}

// Connection mirrors servicenetworking.Connection. Service has the form
// "services/{service}".
type Connection struct {
	Network               string   `json:"network,omitempty"`
	Peering               string   `json:"peering,omitempty"`
	ReservedPeeringRanges []string `json:"reservedPeeringRanges,omitempty"`
	Service               string   `json:"service,omitempty"`
}
