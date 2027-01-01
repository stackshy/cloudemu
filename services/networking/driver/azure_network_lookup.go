package driver

import "context"

// AzureReasonNotFound refuses a network resource that does not exist.
const AzureReasonNotFound = "NotFound"

// AzureNetworkLookup is an OPTIONAL, type-asserted capability implemented by
// the Azure provider only. It finds the resources of the portable model by the
// pair Azure addresses them with. An empty resource group matches every group.
// Each method answers NotFound when there is no such resource.
type AzureNetworkLookup interface {
	FindAzureVNet(ctx context.Context, resourceGroup, name string) (*VPCInfo, error)
	// FindAzureVNetByID finds the network an ARM id refers to, which can be in
	// another subscription than the one of the call.
	FindAzureVNetByID(ctx context.Context, id string) (*VPCInfo, error)
	// FindAzureSubnet takes the driver id of the network and the subnet's name.
	FindAzureSubnet(ctx context.Context, vnetID, name string) (*SubnetInfo, error)
	FindAzureNSG(ctx context.Context, resourceGroup, name string) (*SecurityGroupInfo, error)
	FindAzureRouteTable(ctx context.Context, resourceGroup, name string) (*RouteTable, error)
	FindAzurePublicIP(ctx context.Context, resourceGroup, name string) (*ElasticIP, error)
	FindAzureNATGateway(ctx context.Context, resourceGroup, name string) (*NATGateway, error)
}

// AzureNetworkChildLookup is an OPTIONAL, type-asserted capability implemented
// by the Azure provider only. It finds a child by the driver id of its parent
// and its name, and answers NotFound when there is none.
type AzureNetworkChildLookup interface {
	FindAzureVNetPeering(ctx context.Context, vnetID, name string) (*AzureVNetPeering, error)
	FindAzureRoute(ctx context.Context, routeTableID, name string) (*AzureRoute, error)
	// FindAzureNSGRule finds a rule the caller defined.
	FindAzureNSGRule(ctx context.Context, nsgID, name string) (*AzureNSGRule, error)
	// FindAzureDefaultNSGRule finds a built-in rule. Its name matches in any case.
	FindAzureDefaultNSGRule(ctx context.Context, nsgID, name string) (*AzureNSGRule, error)
	// FindAzureNICIPConfig returns the network interface with only the IP
	// configuration of that name, which matches in any case.
	FindAzureNICIPConfig(ctx context.Context, resourceGroup, nic, name string) (*AzureNIC, error)
}
