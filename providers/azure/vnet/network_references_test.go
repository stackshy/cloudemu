package vnet

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const refGroup = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/"

func newRefMock(t *testing.T) *Mock {
	t.Helper()

	m := New(config.NewOptions())

	for name, cidr := range map[string]string{"a": "10.0.0.0/16", "b": "10.1.0.0/16"} {
		v, err := m.CreateVPC(t.Context(), driver.VPCConfig{CIDRBlock: cidr, Tags: map[string]string{armVNetNameTag: name, armVNetRGTag: "rg"}})
		require.NoError(t, err)

		_, err = m.CreateSubnet(t.Context(), driver.SubnetConfig{VPCID: v.ID, CIDRBlock: cidr, Tags: map[string]string{armSubnetNameTag: "s"}})
		require.NoError(t, err)
	}

	for _, name := range []string{"one", "two"} {
		_, err := m.AllocateAddress(t.Context(), driver.ElasticIPConfig{Tags: map[string]string{tagPublicIPName: name, tagPublicIPGroup: "rg"}})
		require.NoError(t, err)
	}

	return m
}

func refNIC(subnet, address, nsg string) driver.AzureNICConfig {
	return driver.AzureNICConfig{
		IPConfigs: []driver.AzureIPConfig{{Name: "c", SubnetID: subnet, PublicIPID: address}}, NetworkSecurityGroupID: nsg,
	}
}

func checkRefused(t *testing.T, err error, code cerrors.Code, msg string) {
	t.Helper()

	assert.Equal(t, code, cerrors.GetCode(err))
	assert.Equal(t, msg, cerrors.Message(err))
}

func TestNetworkInterfaceReferences(t *testing.T) {
	m := newRefMock(t)
	subnet := refGroup + "virtualNetworks/a/subnets/s"

	for _, tt := range []struct {
		cfg  driver.AzureNICConfig
		code cerrors.Code
		msg  string
	}{
		{refNIC("nope", "", ""), cerrors.InvalidArgument, `malformed subnet id "nope"`},
		{
			refNIC(refGroup+"virtualNetworks/ghost/subnets/s", "", ""), cerrors.InvalidArgument,
			`ipConfiguration references vnet "ghost" which does not exist`,
		},
		{
			refNIC(refGroup+"virtualNetworks/a/subnets/ghost", "", ""), cerrors.InvalidArgument,
			`ipConfiguration references subnet "ghost" which does not exist in vnet "a"`,
		},
		{refNIC(subnet, "nope", ""), cerrors.InvalidArgument, `malformed public IP id "nope"`},
		{
			refNIC(subnet, refGroup+"publicIPAddresses/ghost", ""), cerrors.InvalidArgument,
			`ipConfiguration references public IP "ghost" which does not exist`,
		},
		{refNIC(subnet, "", "nope"), cerrors.InvalidArgument, "malformed networkSecurityGroup id"},
		{refNIC(subnet, "", refGroup+"networkSecurityGroups/ghost"), cerrors.NotFound, "networkSecurityGroup ghost not found"},
	} {
		_, err := m.CreateOrUpdateNetworkInterface(t.Context(), "rg", "nic", tt.cfg)
		checkRefused(t, err, tt.code, tt.msg)
	}

	nic, err := m.CreateOrUpdateNetworkInterface(t.Context(), "rg", "nic", refNIC(subnet, "", ""))
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.4", nic.IPConfigs[0].PrivateIP, "the range comes from the subnet")
}

func TestPublicIPHasOneOwner(t *testing.T) {
	m := newRefMock(t)
	one, two := refGroup+"publicIPAddresses/one", refGroup+"publicIPAddresses/two"
	subnet := refGroup + "virtualNetworks/a/subnets/s"
	gateway := func(name, id string) driver.NATGatewayConfig {
		return driver.NATGatewayConfig{PublicIPIDs: []string{id}, Tags: map[string]string{tagNATGatewayName: name, tagNATGatewayGroup: "rg"}}
	}

	_, err := m.CreateNATGateway(t.Context(), gateway("n", "nope"))
	checkRefused(t, err, cerrors.InvalidArgument, `malformed publicIpAddresses[0].id "nope"`)

	_, err = m.CreateNATGateway(t.Context(), gateway("n", refGroup+"publicIPAddresses/ghost"))
	checkRefused(t, err, cerrors.NotFound, "publicIPAddress ghost not found")

	gw, err := m.CreateNATGateway(t.Context(), gateway("n", one))
	require.NoError(t, err)
	assert.NotEmpty(t, gw.PublicIP)
	require.NoError(t, m.UpdateAzureNATGateway(t.Context(), gw.ID, gateway("n", one)), "its own address")

	for range 2 {
		_, err = m.CreateOrUpdateNetworkInterface(t.Context(), "rg", "nic", refNIC(subnet, two, ""))
		require.NoError(t, err)
	}

	_, err = m.CreateNATGateway(t.Context(), gateway("m", one))
	assert.Equal(t, driver.AzureCodePublicIPAddressInUse, cerrors.ReasonOf(err))
	checkRefused(t, err, cerrors.FailedPrecondition, `public IP "`+one+`" is already associated with NAT gateway "n"`)

	err = m.UpdateAzureNATGateway(t.Context(), gw.ID, gateway("n", two))
	checkRefused(t, err, cerrors.FailedPrecondition, `public IP "`+two+`" is already associated with network interface "nic"`)

	for _, id := range []string{one, two} {
		_, err = m.CreateOrUpdateNetworkInterface(t.Context(), "rg", "other", refNIC(subnet, id, ""))
		assert.Equal(t, driver.AzureCodePublicIPAddressCannotBeAssignedToMultipleIPConfigs, cerrors.ReasonOf(err))
	}
}

func TestStandardPublicIPIsStatic(t *testing.T) {
	m := newRefMock(t)
	cfg := driver.ElasticIPConfig{SKU: "standard", AllocationMethod: "Dynamic"}

	_, err := m.AllocateAddress(t.Context(), cfg)
	assert.Equal(t, driver.AzureCodeStandardSkuPublicIPAddressesCannotBeDynamic, cerrors.ReasonOf(err))

	one, err := m.FindAzurePublicIP(t.Context(), "rg", "one")
	require.NoError(t, err)

	err = m.UpdateAzurePublicIP(t.Context(), one.AllocationID, cfg)
	assert.Equal(t, driver.AzureCodeStandardSkuPublicIPAddressesCannotBeDynamic, cerrors.ReasonOf(err))
}

func TestPeeringRemoteNetwork(t *testing.T) {
	m := newRefMock(t)

	a, err := m.FindAzureVNet(t.Context(), "RG", "a")
	require.NoError(t, err)

	for _, tt := range []struct {
		remote string
		code   cerrors.Code
		msg    string
	}{
		{"", cerrors.InvalidArgument, "remoteVirtualNetwork is required"},
		{"nope", cerrors.InvalidArgument, "malformed remoteVirtualNetwork id"},
		{refGroup + "routeTables/b", cerrors.InvalidArgument, "malformed remoteVirtualNetwork id"},
		{refGroup + "virtualNetworks/ghost", cerrors.NotFound, "virtualNetwork ghost not found"},
		{refGroup + "virtualNetworks/a", cerrors.InvalidArgument, "a virtual network cannot peer with itself"},
	} {
		_, err := m.UpsertAzureVNetPeering(t.Context(), a.ID, driver.AzureVNetPeering{Name: "p", RemoteVirtualNetworkID: tt.remote})
		checkRefused(t, err, tt.code, tt.msg)
	}

	p, err := m.UpsertAzureVNetPeering(t.Context(), a.ID,
		driver.AzureVNetPeering{Name: "p", RemoteVirtualNetworkID: refGroup + "virtualNetworks/b"})
	require.NoError(t, err)
	assert.Equal(t, []string{"10.1.0.0/16"}, p.RemoteAddressSpace)
}
