package vpc

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestReplaceRoute(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	requireNoError(t, err)
	rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
	requireNoError(t, err)
	requireNoError(t, m.CreateRoute(ctx, rt.ID, "0.0.0.0/0", "vgw-1", RouteTargetGateway))

	for _, tc := range []struct{ table, cidr, target, want string }{
		{"rtb-gone", "0.0.0.0/0", "igw-gone", "The route table ID 'rtb-gone' does not exist"},
		{rt.ID, "1.0.0.0/8", "igw-gone", "not found in route table"},
		{rt.ID, "0.0.0.0/0", "igw-gone", "InvalidInternetGatewayID.NotFound"},
	} {
		if err := m.ReplaceRoute(ctx, tc.table, tc.cidr, tc.target, RouteTargetGateway); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ReplaceRoute(%s, %s) = %v, want %q", tc.table, tc.cidr, err, tc.want)
		}
	}

	// A refused call keeps the route.
	assertEqual(t, "vgw-1", routeTarget(t, m, rt.ID, "0.0.0.0/0"))
	requireNoError(t, m.ReplaceRoute(ctx, rt.ID, "0.0.0.0/0", "vgw-2", RouteTargetGateway))
	assertEqual(t, "vgw-2", routeTarget(t, m, rt.ID, "0.0.0.0/0"))
}

func routeTarget(t *testing.T, m *Mock, tableID, cidr string) string {
	t.Helper()

	tables, err := m.DescribeRouteTables(context.Background(), []string{tableID})
	requireNoError(t, err)

	for _, r := range tables[0].Routes {
		if r.DestinationCIDR == cidr {
			return r.TargetID
		}
	}

	return ""
}
