package driver

import "context"

// DescribeFilter is one Filter.N of an AWS EC2 Describe request. Its values are
// alternatives, and may hold the wildcards * and ?.
type DescribeFilter struct {
	Name   string
	Values []string
}

// DescribeFilterer is an OPTIONAL capability, discovered by type assertion: AWS
// EC2 defines per resource type which filters its Describe call takes and what
// they match. A resource is a pointer to one of the types of this package, such
// as *VPCInfo or *RouteTable.
type DescribeFilterer interface {
	// CheckDescribeFilters refuses a filter the type of resource does not have.
	CheckDescribeFilters(ctx context.Context, resource any, filters []DescribeFilter) error
	// MatchDescribeFilters reports whether resource satisfies every filter.
	MatchDescribeFilters(ctx context.Context, resource any, filters []DescribeFilter) bool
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
