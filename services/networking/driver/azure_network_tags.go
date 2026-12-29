package driver

import "context"

// AzureNetworkTagReplacer replaces the entire stored tag collection on the core
// Azure VNet-family resources, backing the ARM resource-level UpdateTags PATCH
// (Microsoft.Network's *Client.UpdateTags), which SETS the tag set wholesale
// rather than merging. It is an OPTIONAL, type-asserted capability that only the
// Azure provider implements (the same pattern as AzureNetworkMetadata /
// AzureNetworkInterfaces); AWS and GCP do not.
//
// Each Replace*Tags method overwrites the resource's tags with exactly the
// supplied map (a nil or empty map clears them) in a single atomic store
// update, and returns NotFound when the resource is absent. The VNet-family
// resources anchored in the cross-cloud store carry wire-internal cloudemu:
// tags the (resourceGroup, name) lookup depends on; ReplaceTags, which the wire
// handler uses, keeps those anchors itself.
type AzureNetworkTagReplacer interface {
	// ReplaceVPCTags sets the virtual network's tags, keyed by its driver id.
	ReplaceVPCTags(ctx context.Context, id string, tags map[string]string) error
	// ReplaceSecurityGroupTags sets the network security group's tags, keyed by
	// its driver id.
	ReplaceSecurityGroupTags(ctx context.Context, id string, tags map[string]string) error
	// ReplaceNATGatewayTags sets the NAT gateway's tags, keyed by its driver id.
	ReplaceNATGatewayTags(ctx context.Context, id string, tags map[string]string) error
	// ReplaceAddressTags sets the public IP address's tags, keyed by its
	// Elastic-IP allocation id.
	ReplaceAddressTags(ctx context.Context, allocationID string, tags map[string]string) error
	// ReplaceNetworkInterfaceTags sets the network interface's tags, keyed by the
	// (resourceGroup, name) ARM addressing pair the NIC store uses.
	ReplaceNetworkInterfaceTags(ctx context.Context, resourceGroup, name string, tags map[string]string) error

	// ReplaceTags sets the tags of one resource of kind, the ARM UpdateTags
	// PATCH, in one store update: a resource deleted meanwhile is NotFound, never
	// re-created. id is the driver id for virtualNetworks,
	// networkSecurityGroups, natGateways and routeTables, the allocation id for
	// publicIPAddresses, and "{resourceGroup}/{name}" for the kinds keyed by
	// resource group and name (networkInterfaces, applicationSecurityGroups,
	// virtualNetworkGateways, localNetworkGateways, connections,
	// publicIPPrefixes and the AzureNetworkResources types). On the kinds that
	// carry AzureInternalTagPrefix anchors, the stored anchors are kept and the
	// caller's reserved keys dropped.
	ReplaceTags(ctx context.Context, kind, id string, tags map[string]string) error
}

// AzureInternalTagPrefix starts the wire-internal anchor tags the Azure wire
// handler stores on virtual networks, network security groups, NAT gateways
// and public IP addresses; ReplaceTags keeps them.
const AzureInternalTagPrefix = "cloudemu:"

// The ARM resource types ReplaceTags addresses besides the AzureNetworkResources
// types.
const (
	AzureTagKindVirtualNetworks           = "virtualNetworks"
	AzureTagKindSecurityGroups            = "networkSecurityGroups"
	AzureTagKindNATGateways               = "natGateways"
	AzureTagKindPublicIPAddresses         = "publicIPAddresses"
	AzureTagKindRouteTables               = "routeTables"
	AzureTagKindNetworkInterfaces         = "networkInterfaces"
	AzureTagKindApplicationSecurityGroups = "applicationSecurityGroups"
	AzureTagKindVirtualNetworkGateways    = "virtualNetworkGateways"
	AzureTagKindLocalNetworkGateways      = "localNetworkGateways"
	AzureTagKindConnections               = "connections"
	AzureTagKindPublicIPPrefixes          = "publicIPPrefixes"
)
