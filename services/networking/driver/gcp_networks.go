package driver

import (
	"context"
	"encoding/json"
)

// Internal tags of a GCP network and subnetwork that hold what the portable
// driver has no field for.
const (
	// GCPLegacyNetworkTag marks ("true") a legacy network, which has a range of
	// its own.
	GCPLegacyNetworkTag = "cloudemu:gcpLegacyNet"
	GCPSubnetPurposeTag = "cloudemu:gcpSubnetPurpose"
	// GCPSubnetSecondaryTag holds the secondary ranges as JSON.
	GCPSubnetSecondaryTag = "cloudemu:gcpSubnetSecondary"
	GCPSubnetStackTag     = "cloudemu:gcpSubnetStack"
	GCPSubnetRoleTag      = "cloudemu:gcpSubnetRole"
	// GCPNetworkRoutingModeTag, GCPNetworkMTUTag and GCPNetworkFwOrderTag hold
	// a network's settings.
	GCPNetworkRoutingModeTag = "cloudemu:gcpNetRoutingMode"
	GCPNetworkMTUTag         = "cloudemu:gcpNetMtu"
	GCPNetworkFwOrderTag     = "cloudemu:gcpNetFwOrder"
)

// Roles of a proxy-only subnetwork.
const (
	GCPSubnetRoleActive = "ACTIVE"
	GCPSubnetRoleBackup = "BACKUP"
)

// GCPProxyOnlyPurpose reports whether a subnetwork of this purpose has a role.
func GCPProxyOnlyPurpose(purpose string) bool {
	switch purpose {
	case "REGIONAL_MANAGED_PROXY", "GLOBAL_MANAGED_PROXY", "INTERNAL_HTTPS_LOAD_BALANCER":
		return true
	}

	return false
}

// GCPSecondaryRange is a secondary range of a subnetwork.
type GCPSecondaryRange struct {
	RangeName   string `json:"rangeName,omitempty"`
	IPCIDRRange string `json:"ipCidrRange,omitempty"`
}

// GCPNetworkSettings are the settings that an insert and a patch share. A zero
// field was not sent.
type GCPNetworkSettings struct {
	MTU         int32
	RoutingMode string
	AutoMode    *bool
	// FirewallPolicyOrder is networkFirewallPolicyEnforcementOrder.
	FirewallPolicyOrder string
}

// GCPNewNetwork is a network insert. Tags holds the rest of the body.
type GCPNewNetwork struct {
	GCPNetworkSettings
	Name      string
	IPv4Range string
	Tags      map[string]string
}

// GCPNewSubnetwork is a subnetwork insert. Network is a URL, a relative path or
// a bare name; Tags holds the rest of the body.
type GCPNewSubnetwork struct {
	Name        string
	Region      string
	Network     string
	IPCIDRRange string
	Role        string
	Purpose     string
	Secondary   []GCPSecondaryRange
	Tags        map[string]string
	StackType   string
	// EnableFlowLogs and LogConfig are the flow log settings. LogConfig is the
	// raw logConfig block.
	EnableFlowLogs *bool
	LogConfig      json.RawMessage
}

// GCPNetworks finds GCP networks and subnetworks by name and checks requests
// for them. A New method runs every check of an insert and returns what the
// create call of the portable driver takes. AWS and Azure do not implement it.
type GCPNetworks interface {
	FindNetworkGCP(ctx context.Context, name string) (*VPCInfo, error)
	NewNetworkGCP(ctx context.Context, n *GCPNewNetwork) (*VPCConfig, error)
	// CheckNetworkPatchGCP checks new settings of the network with driver id.
	CheckNetworkPatchGCP(ctx context.Context, id string, s *GCPNetworkSettings) error
	// PatchNetworkTagsGCP sets and removes tags of the network with driver id in
	// one step.
	PatchNetworkTagsGCP(ctx context.Context, id string, set map[string]string, remove []string) error
	// SwitchToCustomModeGCP makes an auto mode network a custom mode one. Its
	// subnetworks stay, as ordinary ones.
	SwitchToCustomModeGCP(ctx context.Context, name string) error

	// FindSubnetworkGCP matches every region when region is empty.
	FindSubnetworkGCP(ctx context.Context, name, region string) (*SubnetInfo, error)
	NewSubnetworkGCP(ctx context.Context, s *GCPNewSubnetwork) (*SubnetConfig, error)
	// CheckSubnetworkPatchGCP checks a new role and new secondary ranges of the
	// subnetwork with driver id; the empty ones were not sent.
	CheckSubnetworkPatchGCP(ctx context.Context, id, role string, secondary []GCPSecondaryRange) error
	// CheckSubnetworkExpansionGCP checks a wider primary range.
	CheckSubnetworkExpansionGCP(ctx context.Context, id, cidr string) error
	// CheckConnectorRangeGCP checks the network of a Serverless VPC Access
	// connector and, when cidr is set, that no subnetwork of it overlaps cidr.
	CheckConnectorRangeGCP(ctx context.Context, network, cidr string) error
}

// GCPNetworkChecks checks the bodies of addresses, routes and routers, which
// are stored as sent.
type GCPNetworkChecks interface {
	// NewAddressGCP returns the body of a new address with its type, tier and
	// external IP filled in. InsertGCPAddress picks the IP of one in a subnetwork
	// and a VPC_PEERING range. needsIP is true for any other internal address
	// without an IP: the caller gives it one from AllocateGCPAddressIP.
	NewAddressGCP(ctx context.Context, addr *GCPAddress) (body json.RawMessage, needsIP bool, err error)
	// ExternalIPGCP is the IP of the external address name in scope, as long as
	// no other one has it. A Cloud NAT gateway gets one too, without an address.
	ExternalIPGCP(ctx context.Context, scope, name string) string
	CheckNewRouteGCP(ctx context.Context, project string, body json.RawMessage) error
	CheckNewRouterGCP(ctx context.Context, key GCPNetKey, body json.RawMessage) error
	// CheckRouterGCP checks a body that replaces the one of a router.
	CheckRouterGCP(ctx context.Context, body json.RawMessage) error
}
