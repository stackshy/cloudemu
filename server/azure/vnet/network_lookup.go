package vnet

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// find runs one lookup by resource group and name on the driver. An empty
// resource group matches every group.
func find[T any](
	ctx context.Context, n netdriver.Networking, rg, name string,
	get func(l netdriver.AzureNetworkLookup, ctx context.Context, rg, name string) (*T, error),
) (*T, error) {
	l, ok := n.(netdriver.AzureNetworkLookup)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "lookups by name are not supported by this networking driver")
	}

	return get(l, ctx, rg, name)
}

// findChild is find for a child, by the driver id of its parent and its name.
func findChild[T any](
	ctx context.Context, n netdriver.Networking, parentID, name string,
	get func(l netdriver.AzureNetworkChildLookup, ctx context.Context, parentID, name string) (*T, error),
) (*T, error) {
	l, ok := n.(netdriver.AzureNetworkChildLookup)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "lookups by name are not supported by this networking driver")
	}

	return get(l, ctx, parentID, name)
}

func findVNetInGroup(ctx context.Context, n netdriver.Networking, rg, name string) (*netdriver.VPCInfo, error) {
	return find(ctx, n, rg, name, netdriver.AzureNetworkLookup.FindAzureVNet)
}

func findSubnetInVNet(ctx context.Context, n netdriver.Networking, vnetID, name string) (*netdriver.SubnetInfo, error) {
	return find(ctx, n, vnetID, name, netdriver.AzureNetworkLookup.FindAzureSubnet)
}

func findNSGInGroup(ctx context.Context, n netdriver.Networking, rg, name string) (*netdriver.SecurityGroupInfo, error) {
	return find(ctx, n, rg, name, netdriver.AzureNetworkLookup.FindAzureNSG)
}

func findPublicIPByName(ctx context.Context, n netdriver.Networking, rg, name string) (*netdriver.ElasticIP, error) {
	return find(ctx, n, rg, name, netdriver.AzureNetworkLookup.FindAzurePublicIP)
}

func findNATGatewayByName(ctx context.Context, n netdriver.Networking, rg, name string) (*netdriver.NATGateway, error) {
	return find(ctx, n, rg, name, netdriver.AzureNetworkLookup.FindAzureNATGateway)
}

func (h *Handler) findRouteTableInGroup(ctx context.Context, rg, name string) (*netdriver.RouteTable, error) {
	return find(ctx, h.net, rg, name, netdriver.AzureNetworkLookup.FindAzureRouteTable)
}
