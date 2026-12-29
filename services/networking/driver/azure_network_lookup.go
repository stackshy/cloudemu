package driver

import "context"

// AzureNetworkLookup is an OPTIONAL, type-asserted capability implemented by
// the Azure provider only. It finds the resources of the portable model by the
// pair Azure addresses them with. An empty resource group matches every group.
// Each method answers NotFound when there is no such resource.
type AzureNetworkLookup interface {
	FindAzureVNet(ctx context.Context, resourceGroup, name string) (*VPCInfo, error)
	// FindAzureSubnet takes the driver id of the network and the subnet's name.
	FindAzureSubnet(ctx context.Context, vnetID, name string) (*SubnetInfo, error)
	FindAzureNSG(ctx context.Context, resourceGroup, name string) (*SecurityGroupInfo, error)
	FindAzureRouteTable(ctx context.Context, resourceGroup, name string) (*RouteTable, error)
	FindAzurePublicIP(ctx context.Context, resourceGroup, name string) (*ElasticIP, error)
	FindAzureNATGateway(ctx context.Context, resourceGroup, name string) (*NATGateway, error)
}
