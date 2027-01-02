package driver

import (
	"context"
	"strings"
)

// The Azure network rules that cross services: what a network interface, a
// private endpoint and a load balancer read from or write to each other. The
// Azure provider owns them; this file holds the shapes they share.

// ARM codes of the cross-service network rules, carried as the error reason.
const (
	// AzureCodeInvalidResourceReference refuses a reference to a resource that
	// does not exist.
	AzureCodeInvalidResourceReference = "InvalidResourceReference"
	// AzureCodePublicIPAddressInUse refuses a NAT gateway the public IP another resource holds.
	AzureCodePublicIPAddressInUse = "PublicIPAddressInUse"
	// AzureCodePublicIPAddressCannotBeAssignedToMultipleIPConfigs refuses a network interface such an address.
	AzureCodePublicIPAddressCannotBeAssignedToMultipleIPConfigs = "PublicIPAddressCannotBeAssignedToMultipleIpConfigs"
	// AzureCodeStandardSkuPublicIPAddressesCannotBeDynamic refuses a dynamic address of the Standard SKU.
	AzureCodeStandardSkuPublicIPAddressesCannotBeDynamic = "StandardSkuPublicIPAddressesCannotBeDynamic"
	// AzureCodeInvalidCIDRNotation refuses an address space that is no list of ranges.
	AzureCodeInvalidCIDRNotation = "InvalidCIDRNotation"
	// The codes of a bad subnet range and of deleting a resource in use.
	AzureCodeInUseSubnetCannotBeDeleted               = "InUseSubnetCannotBeDeleted"
	AzureCodeInUseNetworkSecurityGroupCannotBeDeleted = "InUseNetworkSecurityGroupCannotBeDeleted"
	AzureCodeInUseRouteTableCannotBeDeleted           = "InUseRouteTableCannotBeDeleted"
	AzureCodeInUseNatGatewayCannotBeDeleted           = "InUseNatGatewayCannotBeDeleted"
	AzureCodeNetcfgSubnetRangeOutsideVnet             = "NetcfgSubnetRangeOutsideVnet"
	AzureCodeNetcfgSubnetRangesOverlap                = "NetcfgSubnetRangesOverlap"
	AzureCodePublicIPAddressCannotBeDeleted           = "PublicIPAddressCannotBeDeleted"
	// AzureCodeEffectiveRoutesUnavailable refuses the effective routes of a
	// network interface that is not on a running virtual machine.
	AzureCodeEffectiveRoutesUnavailable = "BadRequest"
)

// AzurePrivateDNSRecordSet is one record set a private endpoint keeps in a
// private DNS zone.
type AzurePrivateDNSRecordSet struct {
	RecordType  string
	Name        string
	FQDN        string
	TTL         int64
	IPAddresses []string
}

// AzureEffectiveRoute is one route that applies to a network interface.
type AzureEffectiveRoute struct {
	Name                       string
	Source                     string // "Default" or "User"
	State                      string // "Active" or "Invalid"
	AddressPrefix              string
	NextHopType                string
	NextHopIPAddress           string // empty when the next hop has no address
	DisableBgpRoutePropagation bool
}

// AzureEffectiveRoutes is an OPTIONAL, type-asserted capability next to
// AzureNetworkInterfaces, implemented by the Azure provider only.
type AzureEffectiveRoutes interface {
	// ListAzureEffectiveRoutes returns the system routes of the network
	// interface's virtual network followed by the user routes of its subnet. A
	// system route a user route replaces is Invalid. An interface that is not
	// attached, or whose virtual machine does not run, is refused with the
	// reason AzureCodeEffectiveRoutesUnavailable.
	ListAzureEffectiveRoutes(ctx context.Context, resourceGroup, name string) ([]AzureEffectiveRoute, error)
}

// AzureSubnetRange is a subnet and its address prefix.
type AzureSubnetRange struct {
	Name string
	CIDR string

	// Stored marks a subnet the virtual network already has and the request
	// gives no prefix for.
	Stored bool
}

// AzureSubnetRules are the ARM checks of a subnet. Only the Azure VNet mock
// implements them.
type AzureSubnetRules interface {
	// CheckSubnetUnused refuses a subnet that a network interface still uses.
	CheckSubnetUnused(ctx context.Context, subnetID string) error
	// CheckSubnetRanges refuses the prefixes of a subnet that are no CIDR
	// blocks, carry host bits, are IPv4 ranges smaller than /29, lie outside the
	// virtual network, or are taken by another subnet of it.
	CheckSubnetRanges(ctx context.Context, vpcID, name string, prefixes []string) error
	// CheckSubnetsInSpace refuses an address space for the virtual network that
	// is no list of CIDR blocks or that leaves out one of its subnets. It also
	// refuses a subnet prefix that CheckSubnetRanges refuses on its own or that
	// overlaps another subnet in the list, except for a Stored one. An empty
	// space leaves out nothing.
	CheckSubnetsInSpace(ctx context.Context, vnetName string, space []string, subnets []AzureSubnetRange) error
}

// AzureVNetPut is what a PUT of a virtual network says about its ranges.
type AzureVNetPut struct {
	ResourceGroup string
	Name          string

	// AddressPrefixes is the address space. None keeps the one the network has.
	AddressPrefixes []string

	// Subnets replaces the subnets of the network. Nil keeps them.
	Subnets []AzureVNetPutSubnet
}

// AzureVNetPutSubnet is a subnet in the body of a virtual network PUT. Without
// prefixes, a subnet the network already has keeps its own.
type AzureVNetPutSubnet struct {
	Name     string
	Prefixes []string
}

// AzureVNetRanges is the address space and the subnets of a virtual network, as
// CheckSubnetsInSpace takes them.
type AzureVNetRanges struct {
	AddressPrefixes []string
	Subnets         []AzureSubnetRange
}

// AzureVNetPuts is an OPTIONAL, type-asserted capability next to Networking,
// implemented by the Azure provider only.
type AzureVNetPuts interface {
	// AzureRangesAfterPut returns the ranges the network has after the PUT: those
	// of the PUT, and the stored ones for what it leaves out. It changes nothing.
	AzureRangesAfterPut(ctx context.Context, put *AzureVNetPut) (*AzureVNetRanges, error)
}

// AzureResourceID is a parsed ARM id of a resource in a resource group, or of
// one of its direct children (Child and ChildName, else empty).
type AzureResourceID struct {
	Subscription  string
	ResourceGroup string
	Type          string
	Name          string
	Child         string
	ChildName     string
}

// Segment counts of the ids ParseAzureResourceID accepts.
const (
	azureResourceSegments = 8  // subscriptions/{s}/resourceGroups/{rg}/providers/{ns}/{type}/{name}
	azureChildSegments    = 10 // ... /{child}/{childName}
)

// ParseAzureResourceID splits an ARM resource id. ok is false for anything but
// a resource in a resource group or its direct child.
func ParseAzureResourceID(id string) (res AzureResourceID, ok bool) {
	p := strings.Split(strings.Trim(id, "/"), "/")
	if len(p) != azureResourceSegments && len(p) != azureChildSegments {
		return AzureResourceID{}, false
	}

	if !strings.EqualFold(p[0], "subscriptions") || !strings.EqualFold(p[2], "resourceGroups") || !strings.EqualFold(p[4], "providers") {
		return AzureResourceID{}, false
	}

	for _, s := range p {
		if s == "" {
			return AzureResourceID{}, false
		}
	}

	res = AzureResourceID{Subscription: p[1], ResourceGroup: p[3], Type: p[6], Name: p[7]}
	if len(p) == azureChildSegments {
		res.Child, res.ChildName = p[8], p[9]
	}

	return res, true
}
