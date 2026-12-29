package vpc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestDescribeFilters checks for every resource type a filter it has, with a
// value that matches and one that doesn't, and one it doesn't have.
func TestDescribeFilters(t *testing.T) {
	tags := map[string]string{"env": "prod"}
	table := &driver.RouteTable{
		ID: "rtb-1", VPCID: "vpc-1", Tags: tags,
		Associations: []driver.RouteTableAssociation{{ID: "rtbassoc-1", SubnetID: "subnet-1"}, {ID: "rtbassoc-2", RouteTableID: "rtb-1", Main: true}},
	}
	eni := &driver.NetworkInterface{ID: "eni-1", SubnetID: "subnet-1", InstanceID: "i-1", DeviceIndex: 1, SecurityGroups: []string{"sg-1", "sg-2"}}
	acl := &driver.NetworkACL{ID: "acl-1", VPCID: "vpc-1", IsDefault: true, Associations: []driver.NetworkACLAssociation{{SubnetID: "subnet-1"}}}
	dhcp := &driver.DHCPOptions{ID: "dopt-1", Configuration: map[string][]string{"domain-name": {"a.example"}}}

	for _, tc := range []struct {
		resource           any
		name, match, other string
	}{
		{&driver.VPCInfo{ID: "vpc-1"}, "vpc-id", "vpc-*", "vpc-2"},
		{&driver.VPCInfo{}, "dhcp-options-id", "default", "dopt-1"},
		{&driver.VPCInfo{IsDefault: true}, "is-default", "true", "false"},
		{&driver.VPCInfo{Tags: tags}, "tag:env", "prod", "dev"},
		{&driver.VPCInfo{Tags: tags}, "tag-key", "env", "team"},
		{&driver.SubnetInfo{AvailabilityZone: "us-east-1b"}, "availability-zone-id", "us-east-1-az2", "us-east-1-az1"},
		{&driver.InternetGateway{VpcID: "vpc-1", State: IGWStateAttached}, "attachment.state", "available", "attached"},
		{&driver.NATGateway{State: "deleted"}, "state", "deleted", "available"},
		{acl, "association.subnet-id", "subnet-1", "subnet-2"},
		{acl, "default", "true", "false"},
		{table, "association.route-table-id", "rtb-1", "rtb-2"},
		{table, "association.subnet-id", "subnet-1", "subnet-2"},
		{table, "association.main", "true", "yes"},
		{&driver.PeeringConnection{Status: "active"}, "status-code", "active", "deleted"},
		{&driver.ElasticIP{}, "domain", "vpc", "standard"},
		{dhcp, "key", "domain-name", "ntp-servers"},
		{dhcp, "value", "a.example", "b.example"},
		{eni, "group-id", "sg-2", "sg-3"},
		{eni, "attachment.status", "attached", "detached"},
		{eni, "attachment.device-index", "1", "0"},
		{&driver.SecurityGroupInfo{Name: "web"}, "group-name", "web", "db"},
		{&driver.VPCEndpoint{ServiceName: "s3"}, "service-name", "s3", "dynamodb"},
		{&driver.PrefixList{}, "owner-id", newTestMock().opts.AccountID, "AWS"},
		{&driver.ServicePrefixList{Name: "s3"}, "prefix-list-name", "s3", "dynamodb"},
	} {
		m := newTestMock()
		filter := func(name, value string) []driver.DescribeFilter {
			return []driver.DescribeFilter{{Name: name, Values: []string{value}}}
		}

		requireNoError(t, m.checkDescribeFilters(tc.resource, filter(tc.name, "")))

		if err := m.checkDescribeFilters(tc.resource, filter("nope", "")); !errors.IsInvalidArgument(err) {
			t.Errorf("%T: unknown filter err = %v, want InvalidArgument", tc.resource, err)
		}

		if !m.matchDescribeFilters(tc.resource, filter(tc.name, tc.match)) {
			t.Errorf("%T: %s=%s does not match", tc.resource, tc.name, tc.match)
		}

		if m.matchDescribeFilters(tc.resource, filter(tc.name, tc.other)) {
			t.Errorf("%T: %s=%s matches", tc.resource, tc.name, tc.other)
		}
	}
}

func TestRouteTablesHaveNoTagFilter(t *testing.T) {
	err := newTestMock().checkDescribeFilters(&driver.RouteTable{}, []driver.DescribeFilter{{Name: "tag:env"}})
	assertError(t, err, true)
}

// TestFilteredDescribes calls the operations: they narrow the resources and
// refuse a filter their type does not have.
func TestFilteredDescribes(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	for _, cidr := range []string{"10.0.0.0/16", "10.1.0.0/16"} {
		_, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: cidr})
		requireNoError(t, err)
	}

	vpcs, err := m.DescribeVPCsFiltered(ctx, nil, []driver.DescribeFilter{{Name: "cidr", Values: []string{"10.1.*"}}})
	requireNoError(t, err)
	assertEqual(t, 1, len(vpcs))
	assertEqual(t, "10.1.0.0/16", vpcs[0].CIDRBlock)

	bad := []driver.DescribeFilter{{Name: "nope", Values: []string{"x"}}}

	for name, describe := range map[string]func() error{
		"vpcs":                 func() error { _, err := m.DescribeVPCsFiltered(ctx, nil, bad); return err },
		"subnets":              func() error { _, err := m.DescribeSubnetsFiltered(ctx, nil, bad); return err },
		"internet gateways":    func() error { _, err := m.DescribeInternetGatewaysFiltered(ctx, nil, bad); return err },
		"nat gateways":         func() error { _, err := m.DescribeNATGatewaysFiltered(ctx, nil, bad); return err },
		"network acls":         func() error { _, err := m.DescribeNetworkACLsFiltered(ctx, nil, bad); return err },
		"route tables":         func() error { _, err := m.DescribeRouteTablesFiltered(ctx, nil, bad); return err },
		"peerings":             func() error { _, err := m.DescribePeeringConnectionsFiltered(ctx, nil, bad); return err },
		"addresses":            func() error { _, err := m.DescribeAddressesFiltered(ctx, nil, bad); return err },
		"dhcp options":         func() error { _, err := m.DescribeDHCPOptionsFiltered(ctx, nil, bad); return err },
		"network interfaces":   func() error { _, err := m.DescribeNetworkInterfacesFiltered(ctx, nil, bad); return err },
		"security groups":      func() error { _, err := m.DescribeSecurityGroupsFiltered(ctx, nil, bad); return err },
		"service prefix lists": func() error { _, err := m.DescribePrefixListsFiltered(ctx, "us-east-1", nil, bad); return err },
		"prefix lists":         func() error { _, err := m.DescribeVisiblePrefixListsFiltered(ctx, "us-east-1", nil, bad); return err },
	} {
		if err := describe(); !errors.IsInvalidArgument(err) {
			t.Errorf("%s: unknown filter err = %v, want InvalidArgument", name, err)
		}
	}

	endpoints, err := m.DescribeVPCEndpointsFiltered(ctx, nil, bad)
	requireNoError(t, err)
	assertEqual(t, 0, len(endpoints))
}
