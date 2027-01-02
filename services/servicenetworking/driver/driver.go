// Package driver defines the GCP Service Networking contract: the private
// services access connections of a VPC network. It is GCP-only. Connection
// carries the JSON names of the servicenetworking v1 API.
package driver

import "context"

// ServiceNetworking keeps one connection per service and consumer network, addressed by
// the network's name ("projects/{p}/global/networks/{n}").
//
//cloudemu:primary
type ServiceNetworking interface {
	// Connect peers a network with a service. Reconnecting may not change ranges.
	Connect(ctx context.Context, cfg ConnectionConfig) (*Connection, error)
	// UpdateConnection changes an existing connection according to its update mask.
	UpdateConnection(ctx context.Context, cfg ConnectionConfig) (*Connection, error)
	// DeleteConnection removes a network's sole connection, if any.
	// When several services share the network, use DeleteServiceConnection.
	DeleteConnection(ctx context.Context, network string) error
	// DeleteServiceConnection removes the named connection of a service.
	DeleteServiceConnection(ctx context.Context, service, peering, network string) error
	// ListConnections lists all services on a network, or on AllNetworks.
	ListConnections(ctx context.Context, network string) ([]Connection, error)
	// ListServiceConnections filters by service and network, sorted by network then service.
	ListServiceConnections(ctx context.Context, service, network string) ([]Connection, error)
}

const (
	// AllServices addresses every service in ListServiceConnections.
	AllServices = "-"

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

	// Update is ignored by Connect. A nil value uses the zero options.
	Update *UpdateOptions
}

// UpdateOptions names the peering and fields to update. An empty mask
// updates all fields. Dropping a range requires Force.
type UpdateOptions struct {
	Peering    string
	UpdateMask []string
	Force      bool
}

// Connection mirrors servicenetworking.Connection. Service has the form
// "services/{service}".
type Connection struct {
	Network               string   `json:"network,omitempty"`
	Peering               string   `json:"peering,omitempty"`
	ReservedPeeringRanges []string `json:"reservedPeeringRanges,omitempty"`
	Service               string   `json:"service,omitempty"`
}
