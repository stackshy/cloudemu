package driver

import "context"

// DescribeFilter is one Filter.N of an AWS EC2 Describe request. Its values are
// alternatives, and may hold the wildcards * and ?.
type DescribeFilter struct {
	Name   string
	Values []string
}

// FilteredDescriber is an OPTIONAL capability, discovered by type assertion: the
// Describe calls of AWS EC2 with filters. Each resource type has its own filters,
// and another one is InvalidArgument. Only VPC endpoints take any filter: one
// they do not have matches none of them.
type FilteredDescriber interface {
	DescribeVPCsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]VPCInfo, error)
	DescribeSubnetsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]SubnetInfo, error)
	DescribeInternetGatewaysFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]InternetGateway, error)
	DescribeNATGatewaysFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]NATGateway, error)
	DescribeNetworkACLsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]NetworkACL, error)
	DescribeRouteTablesFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]RouteTable, error)
	DescribePeeringConnectionsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]PeeringConnection, error)
	DescribeAddressesFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]ElasticIP, error)
	DescribeDHCPOptionsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]DHCPOptions, error)
	DescribeNetworkInterfacesFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]NetworkInterface, error)
	DescribeSecurityGroupsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]SecurityGroupInfo, error)
	DescribeVPCEndpointsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]VPCEndpoint, error)
	DescribePrefixListsFiltered(ctx context.Context, region string, ids []string, filters []DescribeFilter) ([]ServicePrefixList, error)
	// DescribeVisiblePrefixListsFiltered narrows PrefixListVersions.DescribeVisiblePrefixLists.
	DescribeVisiblePrefixListsFiltered(ctx context.Context, region string, ids []string, filters []DescribeFilter) ([]PrefixList, error)
}

// SecurityGroupRuleInfo is one rule with the group and the side it is in.
type SecurityGroupRuleInfo struct {
	GroupID string
	Egress  bool
	Rule    SecurityRule
}

// SecurityGroupRuleDescriber is an OPTIONAL capability, discovered by type
// assertion: AWS EC2 lists the rules of all groups.
type SecurityGroupRuleDescriber interface {
	// DescribeSecurityGroupRules returns the rules that satisfy every filter and,
	// when ruleIDs is not empty, have one of its ids.
	DescribeSecurityGroupRules(ctx context.Context, ruleIDs []string, filters []DescribeFilter) ([]SecurityGroupRuleInfo, error)
}
