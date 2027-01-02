package driver

import "context"

// Azure virtual networks and network security groups carry ARM-specific fields
// the cross-cloud VPC / SecurityGroup model cannot represent: a region, the
// full multi-entry address-prefix list, and security rules with an Azure
// priority / access / direction / service-tag shape. Rather than widen the
// AWS-shaped structs (or force AWS/GCP to carry fields they never populate),
// the Azure provider stores these alongside the cross-cloud resource and
// exposes them through AzureNetworkMetadata, an OPTIONAL capability discovered
// by type assertion, the same pattern as AzureNetworkInterfaces.

// AzureVNetMetadata holds the Azure-only virtual-network fields (region and the
// full address-prefix list). The cross-cloud VPCInfo keeps a single CIDR; this
// records every prefix and the creation region so a Get round-trips faithfully.
type AzureVNetMetadata struct {
	Location string
	// AddressPrefixes is the whole address space. A PutAzureVNetMetadata without
	// any keeps the ones stored.
	AddressPrefixes []string
	// ResourceGUID is the persisted identifier ARM reports as
	// properties.resourceGuid: stable for the resource's lifetime and
	// regenerated only if it is deleted and recreated. The provider assigns it
	// on first PutAzureVNetMetadata and preserves it across every later PUT;
	// callers building a metadata value to store should leave it empty and let
	// the provider fill it in.
	ResourceGUID string
}

// AzureNSGRule is one Azure network-security-group security rule, with the
// priority / access / direction / service-tag fields the cross-cloud
// SecurityRule model omits. Ports and address prefixes are kept verbatim as the
// ARM strings ("*", "VirtualNetwork", "10.0.0.0/24", "80", "0-65535").
type AzureNSGRule struct {
	Name                     string
	Description              string
	Protocol                 string
	SourceAddressPrefix      string
	DestinationAddressPrefix string
	SourcePortRange          string
	DestinationPortRange     string
	Access                   string
	Direction                string
	Priority                 int
	// SourceAddressPrefixes / DestinationAddressPrefixes and SourcePortRanges /
	// DestinationPortRanges are the ARM plural (string[]) forms of the matching
	// singular fields above (properties.sourceAddressPrefixes etc.). A caller
	// sends either the singular or the plural form of each pair, never both,
	// and real Azure round-trips exactly what was sent, so these are kept
	// verbatim and stay empty when the singular form was used.
	SourceAddressPrefixes      []string
	DestinationAddressPrefixes []string
	SourcePortRanges           []string
	DestinationPortRanges      []string
	// SourceASGs / DestinationASGs are the ARM resource ids of the application
	// security groups a rule matches on (properties.sourceApplicationSecurityGroups
	// / destinationApplicationSecurityGroups), an alternative to the address-prefix
	// fields. Kept verbatim so a Get round-trips exactly what the caller sent;
	// empty when none were submitted, so an address-prefix rule is byte-unchanged.
	SourceASGs      []string
	DestinationASGs []string
}

// AzureNSGMetadata holds the Azure-only network-security-group fields (region
// and the caller's custom security rules). The built-in default rules are
// synthesized on read and are not stored here.
type AzureNSGMetadata struct {
	Location      string
	SecurityRules []AzureNSGRule
	// ResourceGUID is the persisted identifier ARM reports as
	// properties.resourceGuid: stable for the resource's lifetime and
	// regenerated only if it is deleted and recreated. The provider assigns it
	// on first PutAzureNSGMetadata and preserves it across every later PUT;
	// callers building a metadata value to store should leave it empty and let
	// the provider fill it in.
	ResourceGUID string
}

// AzureRoute is one Azure route-table route, with the name / next-hop shape the
// cross-cloud Route model (DestinationCIDR / TargetID / TargetType) cannot
// represent. AddressPrefix and NextHopIPAddress are kept verbatim as the ARM
// strings ("10.0.0.0/24", "10.0.1.4") so a Get round-trips exactly what the
// caller sent. NextHopType is one of VirtualAppliance / VnetLocal / Internet /
// VirtualNetworkGateway / None.
type AzureRoute struct {
	Name             string
	AddressPrefix    string
	NextHopType      string
	NextHopIPAddress string
}

// AzureRouteTableMetadata holds the Azure-only route-table fields (region, the
// caller's routes and user tags). The cross-cloud RouteTable model cannot carry
// the ARM route shape, so it is stored alongside the driver route table and
// keyed by that route table's driver id.
type AzureRouteTableMetadata struct {
	Location string
	Routes   []AzureRoute
	Tags     map[string]string
	// DisableBgpRoutePropagation is Microsoft.Network's
	// disableBgpRoutePropagation flag (default false). Kept as a pointer so an
	// explicit false round-trips distinctly from "unset" and a repeat PUT that
	// omits it does not silently flip the stored value.
	DisableBgpRoutePropagation *bool
}

// Azure virtual-network peering states, matching Microsoft.Network's
// VirtualNetworkPeeringState. A peering reports Initiated until its
// reciprocal peering (a peering on the remote VNet pointing back at this
// one) also exists, at which point both report Connected. See "Virtual
// network peering" (learn.microsoft.com/azure/virtual-network/
// virtual-network-peering-overview) and the VirtualNetworkPeeringPropertiesFormat
// REST shape (learn.microsoft.com/rest/api/virtualnetwork/virtual-network-peerings/create-or-update).
const (
	AzurePeeringStateInitiated    = "Initiated"
	AzurePeeringStateConnected    = "Connected"
	AzurePeeringStateDisconnected = "Disconnected"
)

// AzureVNetPeering is one Azure virtualNetworkPeerings sub-resource: a
// one-sided link from its parent virtual network to a remote one. Unlike the
// cross-cloud PeeringConnection (a single symmetric object linking two VPCs),
// ARM models each direction of a VNet peering as its own resource, addressed
// by (parent VNet, peering name) and carrying its own traffic/gateway flags.
type AzureVNetPeering struct {
	Name                      string
	RemoteVirtualNetworkID    string
	RemoteAddressSpace        []string
	AllowVirtualNetworkAccess bool
	AllowForwardedTraffic     bool
	AllowGatewayTransit       bool
	UseRemoteGateways         bool
	PeeringState              string
}

// AzureNetworkMetadata is an OPTIONAL, type-asserted capability. The Azure
// provider stores the ARM-specific virtual-network and network-security-group
// fields the cross-cloud Networking interface cannot represent, keyed by the
// driver resource id (the VPC / security-group id). AWS and GCP do not
// implement it.
type AzureNetworkMetadata interface {
	PutAzureVNetMetadata(ctx context.Context, id string, meta AzureVNetMetadata) error
	GetAzureVNetMetadata(ctx context.Context, id string) (AzureVNetMetadata, bool)
	DeleteAzureVNetMetadata(ctx context.Context, id string)

	PutAzureNSGMetadata(ctx context.Context, id string, meta AzureNSGMetadata) error
	GetAzureNSGMetadata(ctx context.Context, id string) (AzureNSGMetadata, bool)
	DeleteAzureNSGMetadata(ctx context.Context, id string)

	// UpsertAzureNSGRule creates or replaces a single custom security rule by
	// name, leaving every sibling rule untouched: the atomic read-modify-write
	// the SecurityRules sub-resource CRUD (securityRules/{ruleName}) needs.
	// Returns NotFound when the network security group itself doesn't exist.
	UpsertAzureNSGRule(ctx context.Context, id string, rule AzureNSGRule) (AzureNSGMetadata, error)
	// DeleteAzureNSGRule removes a single custom security rule by name, leaving
	// every sibling rule untouched. Returns NotFound when either the network
	// security group or the named rule doesn't exist.
	DeleteAzureNSGRule(ctx context.Context, id string, ruleName string) error

	// UpsertAzureVNetPeering creates or replaces a single virtualNetworkPeerings
	// sub-resource by name on the VNet with the given driver id, leaving every
	// sibling peering untouched: the atomic read-modify-write the peerings
	// sub-resource CRUD needs. Returns NotFound when the virtual network itself
	// doesn't exist.
	UpsertAzureVNetPeering(ctx context.Context, vnetID string, peering AzureVNetPeering) (AzureVNetPeering, error)
	// GetAzureVNetPeering returns one stored peering by name.
	GetAzureVNetPeering(ctx context.Context, vnetID, peeringName string) (AzureVNetPeering, bool)
	// ListAzureVNetPeerings returns every peering stored for a VNet, ordered by
	// name.
	ListAzureVNetPeerings(ctx context.Context, vnetID string) []AzureVNetPeering
	// DeleteAzureVNetPeering removes a single peering by name, leaving every
	// sibling peering untouched. Returns NotFound when either the virtual
	// network or the named peering doesn't exist.
	DeleteAzureVNetPeering(ctx context.Context, vnetID, peeringName string) error
	// SetAzureVNetPeeringState atomically updates just the peeringState field of
	// one stored peering, used to sync the reciprocal side of a two-way peering
	// once it also exists, without touching that peering's other properties.
	// Returns NotFound when either the virtual network or the named peering
	// doesn't exist.
	SetAzureVNetPeeringState(ctx context.Context, vnetID, peeringName, state string) error

	// UpdateAzurePublicIP overwrites the mutable fields of an existing public IP
	// (SKU, allocation method, idle timeout, DNS label, tags) in place, keyed by
	// its allocation id, so a repeat ARM CreateOrUpdate PUT to the same
	// publicIPAddresses/{name} updates the resource rather than allocating a
	// duplicate. Its allocation id, address and any association are preserved.
	// Returns NotFound when no public IP has that allocation id.
	UpdateAzurePublicIP(ctx context.Context, allocationID string, cfg ElasticIPConfig) error

	// PutAzureRouteTableMetadata stores the Azure-only route-table fields (region,
	// routes and user tags) for the route table with the given driver id,
	// replacing any previously stored metadata (a repeat ARM CreateOrUpdate PUT is
	// a full replacement).
	PutAzureRouteTableMetadata(ctx context.Context, id string, meta AzureRouteTableMetadata) error
	// GetAzureRouteTableMetadata returns the stored Azure route-table metadata for
	// id.
	GetAzureRouteTableMetadata(ctx context.Context, id string) (AzureRouteTableMetadata, bool)
	// DeleteAzureRouteTableMetadata drops the stored metadata for id (called when
	// the route table is deleted).
	DeleteAzureRouteTableMetadata(ctx context.Context, id string)
	// UpsertAzureRoute creates or replaces a single route by name in the route
	// table with the given driver id, via an atomic read-modify-write on the
	// stored metadata that leaves every sibling route (and the table's other
	// fields) untouched: the routes sub-resource CRUD's (azurerm_route)
	// mutation. Returns NotFound when no route table has that id.
	UpsertAzureRoute(ctx context.Context, id string, route AzureRoute) (AzureRouteTableMetadata, error)
	// DeleteAzureRoute removes a single route by name from the route table with
	// the given driver id via an atomic read-modify-write, leaving every sibling
	// route untouched. Returns NotFound when the route table or the route is
	// missing.
	DeleteAzureRoute(ctx context.Context, id, routeName string) error

	// UpdateAzureNATGateway re-applies the mutable fields of an existing NAT
	// gateway (its bound public-IP allocation, tags, sku, idle timeout and
	// zones, taken from cfg), keyed by its id, so a
	// repeat ARM CreateOrUpdate PUT re-associates the public IP and reflects tag
	// changes rather than discarding them. A changed allocation id rebinds the
	// public IP (freeing the previous one); an empty one detaches it. Returns
	// NotFound when the NAT gateway doesn't exist.
	UpdateAzureNATGateway(ctx context.Context, id string, cfg NATGatewayConfig) error
}
