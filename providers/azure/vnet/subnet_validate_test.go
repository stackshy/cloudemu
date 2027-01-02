package vnet

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestDeleteInUse checks that a resource another one uses cannot be deleted
// alone, while its whole resource group can.
func TestDeleteInUse(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	id := func(kind, name string) string { return m.resourceID(ctx, "rg", kind, name) }

	vnet, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{
		armVNetNameTag: "vn", armVNetRGTag: "rg",
	}})
	require.NoError(t, err)

	nsg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "nsg", VPCID: vnet.ID, Tags: map[string]string{
		tagNSGName: "nsg", tagNSGGroup: "rg",
	}})
	require.NoError(t, err)

	table, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vnet.ID, Tags: map[string]string{
		armRouteTableNameTag: "rt", tagRouteTableGroup: "rg",
	}})
	require.NoError(t, err)

	address, err := m.AllocateAddress(ctx, driver.ElasticIPConfig{Tags: map[string]string{tagPublicIPName: "pip", tagPublicIPGroup: "rg"}})
	require.NoError(t, err)

	subnet, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vnet.ID, CIDRBlock: "10.0.1.0/24", Tags: map[string]string{
		armSubnetNameTag: "s", armSubnetRouteTableTag: id("routeTables", "rt"), armSubnetNATTag: id("natGateways", "nat"),
	}})
	require.NoError(t, err)

	gateway, err := m.CreateNATGateway(ctx, driver.NATGatewayConfig{SubnetID: subnet.ID, Tags: map[string]string{
		tagNATGatewayName: "nat", tagNATGatewayGroup: "rg",
	}})
	require.NoError(t, err)

	_, err = m.CreateOrUpdateNetworkInterface(ctx, "rg", "nic", driver.AzureNICConfig{
		NetworkSecurityGroupID: id("networkSecurityGroups", "nsg"),
		IPConfigs: []driver.AzureIPConfig{{
			Name: "ipc", SubnetID: id("virtualNetworks", "vn") + "/subnets/s", PublicIPID: id("publicIPAddresses", "pip"),
		}},
	})
	require.NoError(t, err)

	for name, c := range map[string]struct {
		err  error
		code string
	}{
		"network":     {m.DeleteVPC(ctx, vnet.ID), driver.AzureCodeInUseSubnetCannotBeDeleted},
		"subnet":      {m.DeleteSubnet(ctx, subnet.ID), driver.AzureCodeInUseSubnetCannotBeDeleted},
		"group":       {m.DeleteSecurityGroup(ctx, nsg.ID), driver.AzureCodeInUseNetworkSecurityGroupCannotBeDeleted},
		"route table": {m.DeleteRouteTable(ctx, table.ID), driver.AzureCodeInUseRouteTableCannotBeDeleted},
		"gateway":     {m.DeleteNATGateway(ctx, gateway.ID), driver.AzureCodeInUseNatGatewayCannotBeDeleted},
		"address":     {m.ReleaseAddress(ctx, address.AllocationID), driver.AzureCodePublicIPAddressCannotBeDeleted},
	} {
		if got := cerrors.ReasonOf(c.err); got != c.code {
			t.Errorf("deleting the %s: reason %q, want %q (%v)", name, got, c.code, c.err)
		}
	}

	require.NoError(t, m.Purge(ctx, scope.Scope{ResourceGroup: "rg"}))

	if left, _ := m.DescribeSecurityGroups(ctx, []string{nsg.ID}); len(left) != 0 {
		t.Error("the network security group outlived its resource group")
	}
}

func TestSubnetRanges(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vnet, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{armVNetNameTag: "vn"}})
	require.NoError(t, err)

	create := func(name, cidr string) (string, error) {
		subnet, err := m.CreateSubnet(ctx, driver.SubnetConfig{
			VPCID: vnet.ID, CIDRBlock: cidr, Tags: map[string]string{armSubnetNameTag: name},
		})
		if err != nil {
			return "", err
		}

		return subnet.ID, nil
	}

	_, err = create("a", "10.0.1.0/24")
	require.NoError(t, err)

	b, err := create("b", "10.0.2.0/24")
	require.NoError(t, err)

	_, err = create("c", "10.0")
	require.True(t, cerrors.IsInvalidArgument(err))

	_, outside := create("c", "10.9.0.0/24")
	_, larger := create("c", "10.0.0.0/8")

	for _, err := range []error{
		outside, larger, m.UpdateSubnetCIDR(ctx, b, "10.9.0.0/24"),
		m.CheckSubnetsInSpace(ctx, "vn", []string{"10.1.0.0/16"}, []driver.AzureSubnetRange{{Name: "a", CIDR: "10.0.1.0/24"}}),
	} {
		require.Equal(t, driver.AzureCodeNetcfgSubnetRangeOutsideVnet, cerrors.ReasonOf(err))
	}

	for _, bad := range []string{"10.0.0", "10.1.2.3/16"} {
		err := m.CheckSubnetsInSpace(ctx, "vn", []string{"10.1.0.0/16", bad}, nil)
		require.Equal(t, driver.AzureCodeInvalidCIDRNotation, cerrors.ReasonOf(err))
	}

	for _, bad := range []string{"224.0.0.0/8", "255.255.255.255/32", "127.0.0.0/8", "169.254.0.0/16", "168.63.129.16/32", "10.1.1.0/24"} {
		err := m.CheckSubnetsInSpace(ctx, "vn", []string{"10.1.0.0/16", bad}, nil)
		require.True(t, cerrors.IsInvalidArgument(err), "%s: want InvalidArgument, got %v", bad, err)
	}

	_, hostBits := create("c", "10.0.3.5/24")

	for _, err := range []error{hostBits, m.UpdateSubnetCIDR(ctx, b, "10.0.2.1/24")} {
		require.Equal(t, driver.AzureCodeInvalidCIDRNotation, cerrors.ReasonOf(err))
	}

	for _, small := range []string{"10.0.4.0/30", "10.0.4.0/31", "10.0.4.0/32"} {
		_, err := create("c", small)
		require.True(t, cerrors.IsInvalidArgument(err), "%s: %v", small, err)
	}

	_, err = create("smallest", "10.0.4.0/29")
	require.NoError(t, err)

	_, over := create("c", "10.0.1.0/28")

	for _, err := range []error{over, m.UpdateSubnetCIDR(ctx, b, "10.0.0.0/20")} {
		require.Equal(t, driver.AzureCodeNetcfgSubnetRangesOverlap, cerrors.ReasonOf(err))
	}

	require.NoError(t, m.UpdateSubnetCIDR(ctx, b, "10.0.2.0/25"), "a subnet does not overlap itself")
}

func TestCheckSubnetsInSpacePrefixes(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, space := range [][]string{{"10.5.0.0/16"}, nil} {
		for _, bad := range []string{"10.5.0.0/30", "10.5.0.5/24", "10.5"} {
			err := m.CheckSubnetsInSpace(ctx, "vn", space, []driver.AzureSubnetRange{{Name: "a", CIDR: "10.5.1.0/24"}, {Name: "b", CIDR: bad}})
			require.True(t, cerrors.IsInvalidArgument(err), "%s: %v", bad, err)
		}
	}

	stored := []driver.AzureSubnetRange{{Name: "old", CIDR: "10.5.0.0/30", Stored: true}}
	require.NoError(t, m.CheckSubnetsInSpace(ctx, "vn", []string{"10.5.0.0/16"}, stored), "a stored subnet is not held to the /29 limit")

	err := m.CheckSubnetsInSpace(ctx, "vn", []string{"10.6.0.0/16"}, stored)
	require.Equal(t, driver.AzureCodeNetcfgSubnetRangeOutsideVnet, cerrors.ReasonOf(err))
}

func TestCheckSubnetsInSpaceOverlap(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	wide := driver.AzureSubnetRange{Name: "a", CIDR: "10.5.0.0/23"}
	inside := driver.AzureSubnetRange{Name: "b", CIDR: "10.5.1.0/24"}
	storedWide, storedInside := wide, inside
	storedWide.Stored, storedInside.Stored = true, true

	for _, c := range []struct {
		name    string
		subnets []driver.AzureSubnetRange
		refused string
	}{
		{"both new", []driver.AzureSubnetRange{wide, inside}, "b"},
		{"inside a stored one", []driver.AzureSubnetRange{storedWide, inside}, "b"},
		{"around a stored one", []driver.AzureSubnetRange{wide, storedInside}, "a"},
		{"both stored", []driver.AzureSubnetRange{storedWide, storedInside}, ""},
		{"next to each other", []driver.AzureSubnetRange{wide, {Name: "b", CIDR: "10.5.2.0/24"}}, ""},
		{"two ranges of one subnet", []driver.AzureSubnetRange{{Name: "a", CIDR: "10.5.0.0/24"}, {Name: "a", CIDR: "10.5.1.0/24"}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := m.CheckSubnetsInSpace(ctx, "vn", []string{"10.5.0.0/16"}, c.subnets)
			if c.refused == "" {
				require.NoError(t, err)
				return
			}

			require.Equal(t, driver.AzureCodeNetcfgSubnetRangesOverlap, cerrors.ReasonOf(err))
			require.Contains(t, cerrors.Message(err), "Subnet '"+c.refused+"'")
		})
	}
}

func TestAzureRangesAfterPut(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vnet, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.5.0.0/16", Tags: map[string]string{armVNetNameTag: "vn", armVNetRGTag: "rg"}})
	require.NoError(t, err)

	both := []string{"10.5.0.0/16", "10.6.0.0/16"}
	require.NoError(t, m.PutAzureVNetMetadata(ctx, vnet.ID, driver.AzureVNetMetadata{AddressPrefixes: both}))
	require.NoError(t, m.PutAzureVNetMetadata(ctx, vnet.ID, driver.AzureVNetMetadata{Location: "westus"}))

	meta, ok := m.GetAzureVNetMetadata(ctx, vnet.ID)
	require.True(t, ok)
	require.Equal(t, both, meta.AddressPrefixes, "an update without an address space keeps it")

	_, err = m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vnet.ID, CIDRBlock: "10.5.9.0/24", Tags: map[string]string{armSubnetNameTag: "kept"}})
	require.NoError(t, err)

	kept := driver.AzureVNetPutSubnet{Name: "kept"}
	with := func(cidr string) []driver.AzureVNetPutSubnet {
		return []driver.AzureVNetPutSubnet{kept, {Name: "new", Prefixes: []string{cidr}}}
	}

	check := func(put driver.AzureVNetPut) error {
		t.Helper()

		after, err := m.AzureRangesAfterPut(ctx, &put)
		require.NoError(t, err)

		return m.CheckSubnetsInSpace(ctx, put.Name, after.AddressPrefixes, after.Subnets)
	}

	for _, c := range []struct {
		name    string
		vnet    string
		space   []string
		subnets []driver.AzureVNetPutSubnet
		code    string
	}{
		{name: "in the second stored range", vnet: "vn", subnets: with("10.6.1.0/24")},
		{name: "outside the stored space", vnet: "vn", subnets: with("10.9.0.0/24"), code: driver.AzureCodeNetcfgSubnetRangeOutsideVnet},
		{name: "on a stored subnet", vnet: "vn", subnets: with("10.5.9.128/25"), code: driver.AzureCodeNetcfgSubnetRangesOverlap},
		{name: "space without a stored subnet", vnet: "vn", space: both[1:], code: driver.AzureCodeNetcfgSubnetRangeOutsideVnet},
		{name: "space without a named subnet", vnet: "vn", space: both[1:], subnets: with("10.6.1.0/24"),
			code: driver.AzureCodeNetcfgSubnetRangeOutsideVnet},
		{name: "space without a dropped subnet", vnet: "vn", space: both[1:], subnets: with("10.6.1.0/24")[1:]},
		{name: "new network", vnet: "other", space: both, subnets: with("10.6.1.0/24")[1:]},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := check(driver.AzureVNetPut{ResourceGroup: "rg", Name: c.vnet, AddressPrefixes: c.space, Subnets: c.subnets})
			if c.code == "" {
				require.NoError(t, err)
				return
			}

			require.Equal(t, c.code, cerrors.ReasonOf(err))
		})
	}

	err = check(driver.AzureVNetPut{ResourceGroup: "rg", Name: "other", AddressPrefixes: both, Subnets: []driver.AzureVNetPutSubnet{kept}})
	require.True(t, cerrors.IsInvalidArgument(err), "a new subnet needs a prefix: %v", err)
}

// Updates without an address space that run beside one with a new space never
// bring the old space back.
func TestPutAzureVNetMetadataConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	both := []string{"10.5.0.0/16", "10.6.0.0/16"}

	require.NoError(t, m.PutAzureVNetMetadata(ctx, "v", driver.AzureVNetMetadata{AddressPrefixes: both}))

	var (
		wg   sync.WaitGroup
		done atomic.Bool
	)

	for range 4 {
		wg.Go(func() {
			for !done.Load() {
				_ = m.PutAzureVNetMetadata(ctx, "v", driver.AzureVNetMetadata{})
			}
		})
	}

	defer wg.Wait()
	defer done.Store(true)

	for i := range 5000 {
		want := both[:1+i%2]
		require.NoError(t, m.PutAzureVNetMetadata(ctx, "v", driver.AzureVNetMetadata{AddressPrefixes: want}))

		meta, _ := m.GetAzureVNetMetadata(ctx, "v")
		require.Equal(t, want, meta.AddressPrefixes)
	}
}

func TestSubnetRangesIPv6(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vnet, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "fd00:db8::/48", Tags: map[string]string{armVNetNameTag: "vn"}})
	require.NoError(t, err)

	require.NoError(t, m.CheckSubnetRanges(ctx, vnet.ID, "a", []string{"fd00:db8:0:1::/64"}), "an IPv6 mask is longer than 29")

	err = m.CheckSubnetRanges(ctx, vnet.ID, "a", []string{"fd00:db8:0:1::5/64"})
	require.Equal(t, driver.AzureCodeInvalidCIDRNotation, cerrors.ReasonOf(err))
}

func TestCheckAzureIPAddress(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vnet, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{armVNetNameTag: "v", armVNetRGTag: "rg"}})
	if err != nil {
		t.Fatal(err)
	}

	_, err = m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vnet.ID, CIDRBlock: "10.0.0.0/29", Tags: map[string]string{armSubnetNameTag: "s"}})
	if err != nil {
		t.Fatal(err)
	}

	_, err = m.CreateOrUpdateNetworkInterface(ctx, "rg", "nic", driver.AzureNICConfig{Location: "eastus", IPConfigs: []driver.AzureIPConfig{{
		Name: "one", PrivateIP: "10.0.0.5", AllocationMethod: allocationStatic,
		SubnetID: "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/v/subnets/s",
	}}})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name, vnet, ip string
		available      bool
		suggestions    []string
		code           cerrors.Code
		message        string
	}{
		{name: "used", vnet: "v", ip: "10.0.0.5", suggestions: []string{"10.0.0.4", "10.0.0.6", "10.0.0.7"}},
		{name: "free", vnet: "v", ip: "10.0.0.6", available: true},
		{name: "outside every subnet", vnet: "v", ip: "10.9.0.5", available: true},
		{name: "malformed", vnet: "v", ip: "x", code: cerrors.InvalidArgument, message: "invalid ipAddress query parameter"},
		{name: "missing network first", vnet: "ghost", ip: "x", code: cerrors.NotFound, message: "virtualNetwork ghost not found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := m.CheckAzureIPAddress(ctx, c.vnet, c.ip)
			if c.message != "" {
				if cerrors.GetCode(err) != c.code || cerrors.Message(err) != c.message {
					t.Fatalf("got %v, want %v %q", err, c.code, c.message)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			if got.Available != c.available || !slices.Equal(got.Suggestions, c.suggestions) {
				t.Errorf("got %+v, want available %v, suggestions %v", got, c.available, c.suggestions)
			}
		})
	}
}
