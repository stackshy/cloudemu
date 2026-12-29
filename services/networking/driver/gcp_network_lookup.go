package driver

import "context"

// Internal tags of a GCP network and subnetwork.
const (
	// GCPAutoModeTag marks ("true") an auto mode network, which gets one
	// subnetwork per region.
	GCPAutoModeTag = "cloudemu:gcpAutoSubnet"
	// GCPNetworkDescriptionTag holds a network's description.
	GCPNetworkDescriptionTag = "cloudemu:gcpNetDesc"
	// GCPSubnetNameTag holds a subnetwork's compute name.
	GCPSubnetNameTag = "cloudemu:gcpSubnetName"
	// GCPSubnetNetworkTag holds the compute name of a subnetwork's network.
	GCPSubnetNetworkTag = "cloudemu:gcpSubnetNet"
)

// GCPDefaultNetwork is the auto mode network a new project gets, which an
// instance that names no network attaches to.
const GCPDefaultNetwork = "default"

// ReasonGCPSubnetworkRequired is the reason of an interface that names a custom
// mode network and no subnetwork.
const ReasonGCPSubnetworkRequired = "SubnetworkRequired"

// GCPInterface is the network interface of an instance as the caller named it.
// A reference is a URL, a relative path, a bare name or a driver id.
type GCPInterface struct {
	Region     string
	Network    string
	Subnetwork string
	// IP is an address, or a reference to a reserved one.
	IP string
}

// GCPMembership is what a GCPInterface resolves to. The references are paths
// relative to the Compute Engine API, or driver ids of resources that API did not
// name. SubnetworkID is "" on a network that API did not make.
type GCPMembership struct {
	VPCID        string
	NetworkID    string
	SubnetworkID string
	IP           string
}

// GCPNetworkLookup is implemented by the GCP networking provider: it resolves
// and checks the network an instance attaches to, and leases its IP.
type GCPNetworkLookup interface {
	SubnetIPs
	ResolveGCPInterface(ctx context.Context, nic *GCPInterface) (*GCPMembership, error)
}
