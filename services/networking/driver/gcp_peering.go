package driver

import "context"

// GCPNetworkPeering is one entry of a GCP network's peerings[]. Each side of
// a peering is its own entry on its own network.
type GCPNetworkPeering struct {
	Name string
	// Network is the peer network. A request may name it by self link,
	// relative path or bare name; a stored entry holds the relative path
	// projects/{p}/global/networks/{n}.
	Network string
	// State is ACTIVE once the peer network has a peering back, INACTIVE
	// until then. It is computed on read and ignored on input.
	State                          string
	StateDetails                   string
	AutoCreateRoutes               bool
	ExchangeSubnetRoutes           bool
	ExportCustomRoutes             *bool
	ImportCustomRoutes             *bool
	ExportSubnetRoutesWithPublicIP *bool
	ImportSubnetRoutesWithPublicIP *bool
	StackType                      string
	UpdateStrategy                 string
}

// GCPPeerings is the GCP-only network peering surface.
// It serves networks.addPeering, removePeering and updatePeering. The
// provider reads, checks and writes a network's peerings in one step under
// its lock, so concurrent changes never lose an entry. AWS and Azure do not
// implement it.
type GCPPeerings interface {
	// ListGCPPeerings returns a network's peerings with their live state.
	// The network is named network in project; a missing one is NotFound.
	ListGCPPeerings(ctx context.Context, project, network string) ([]GCPNetworkPeering, error)
	// AddGCPPeering adds a peering to a network after GCP's checks.
	// A missing name or peer, a peering with itself, a taken name, a second
	// peering to the same peer, and overlapping subnet ranges once the peer
	// peers back are InvalidArgument; a missing network or peer is NotFound.
	AddGCPPeering(ctx context.Context, project, network string, p *GCPNetworkPeering) error
	// RemoveGCPPeering removes the named peering, or returns NotFound.
	RemoveGCPPeering(ctx context.Context, project, network, name string) error
	// UpdateGCPPeering changes the mutable fields of a peering.
	// Only the route exchange flags, stack type and update strategy p sets on
	// the peering named p.Name change; nil and empty fields keep their value.
	// Returns NotFound when the peering is absent.
	UpdateGCPPeering(ctx context.Context, project, network string, p *GCPNetworkPeering) error
}
