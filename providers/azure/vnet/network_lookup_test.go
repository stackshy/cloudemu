package vnet

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestFindAzureNetworkResources(t *testing.T) {
	m := newRefMock(t)
	ctx := t.Context()

	a, err := m.FindAzureVNet(ctx, "", "a")
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.0/16", a.CIDRBlock)

	s, err := m.FindAzureSubnet(ctx, a.ID, "s")
	require.NoError(t, err)
	assert.Equal(t, a.ID, s.VPCID)

	_, err = m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{
		Name: "g", VPCID: a.ID, Tags: map[string]string{tagNSGName: "g", tagNSGGroup: "rg"},
	})
	require.NoError(t, err)

	_, err = m.FindAzureNSG(ctx, "RG", "g")
	require.NoError(t, err)

	for want, find := range map[string]func() error{
		"virtualNetwork a not found":       func() error { return errOnly(m.FindAzureVNet(ctx, "other", "a")) },
		"subnet x not found":               func() error { return errOnly(m.FindAzureSubnet(ctx, a.ID, "x")) },
		"networkSecurityGroup x not found": func() error { return errOnly(m.FindAzureNSG(ctx, "rg", "x")) },
		"routeTable x not found":           func() error { return errOnly(m.FindAzureRouteTable(ctx, "rg", "x")) },
		"publicIPAddress one not found":    func() error { return errOnly(m.FindAzurePublicIP(ctx, "other", "one")) },
		"natGateway x not found":           func() error { return errOnly(m.FindAzureNATGateway(ctx, "rg", "x")) },
	} {
		checkRefused(t, find(), cerrors.NotFound, want)
	}
}

func errOnly[T any](_ T, err error) error { return err }

// TestFindAzureNamedAndChildren checks that a direct call is refused with the
// error the wire shows.
func TestFindAzureNamedAndChildren(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	m.PutAzureLocalNetworkGateway(ctx, driver.AzureLocalNetworkGateway{Name: "l", ResourceGroup: "rg"})

	lng, err := m.FindAzureLocalNetworkGateway(ctx, "RG", "l")
	require.NoError(t, err)
	assert.Equal(t, "l", lng.Name)

	for want, find := range map[string]func() error{
		"virtual network gateway x not found":    func() error { return errOnly(m.FindAzureVirtualNetworkGateway(ctx, "rg", "x")) },
		"local network gateway x not found":      func() error { return errOnly(m.FindAzureLocalNetworkGateway(ctx, "rg", "x")) },
		"connection x not found":                 func() error { return errOnly(m.FindAzureVirtualNetworkGatewayConnection(ctx, "rg", "x")) },
		"private endpoint x not found":           func() error { return errOnly(m.FindAzurePrivateEndpoint(ctx, "rg", "x")) },
		"private link service x not found":       func() error { return errOnly(m.FindAzurePrivateLinkService(ctx, "rg", "x")) },
		"public IP prefix x not found":           func() error { return errOnly(m.FindAzurePublicIPPrefix(ctx, "rg", "x")) },
		"application security group x not found": func() error { return errOnly(m.FindAzureApplicationSecurityGroup(ctx, "rg", "x")) },
	} {
		err := find()
		checkRefused(t, err, cerrors.NotFound, want)
		assert.Equal(t, driver.AzureReasonNotFound, cerrors.ReasonOf(err))
	}

	require.NoError(t, m.PutAzureRouteTableMetadata(ctx, "rt", driver.AzureRouteTableMetadata{Routes: []driver.AzureRoute{{Name: "r", NextHopType: "None"}}}))
	require.NoError(t, errOnly(m.FindAzureRoute(ctx, "rt", "r")))
	checkRefused(t, errOnly(m.FindAzureRoute(ctx, "rt", "R")), cerrors.NotFound, "route R not found")
	checkRefused(t, errOnly(m.FindAzureVNetPeering(ctx, "v", "p")), cerrors.NotFound, "virtual network peering p not found")

	vnet, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	g, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{
		Name: "g", VPCID: vnet.ID, Tags: map[string]string{tagNSGName: "g", tagNSGGroup: "rg"},
	})
	require.NoError(t, err)
	require.NoError(t, m.PutAzureNSGMetadata(ctx, g.ID, driver.AzureNSGMetadata{SecurityRules: []driver.AzureNSGRule{
		inboundRule("ssh", 100, "Allow", "22"),
	}}))
	require.NoError(t, errOnly(m.FindAzureNSGRule(ctx, g.ID, "ssh")))
	checkRefused(t, errOnly(m.FindAzureNSGRule(ctx, g.ID, "SSH")), cerrors.NotFound, "security rule SSH not found")
	require.NoError(t, errOnly(m.FindAzureDefaultNSGRule(ctx, g.ID, "denyallinbound")))
	checkRefused(t, errOnly(m.FindAzureDefaultNSGRule(ctx, g.ID, "x")), cerrors.NotFound,
		"Default security rule x not found in network security group g.")

	_, err = m.CreateOrUpdateNetworkInterface(ctx, "rg", "n", driver.AzureNICConfig{IPConfigs: []driver.AzureIPConfig{
		{Name: "one", Primary: true}, {Name: "two"},
	}})
	require.NoError(t, err)

	nic, err := m.FindAzureNICIPConfig(ctx, "rg", "n", "TWO")
	require.NoError(t, err)
	require.Len(t, nic.IPConfigs, 1)
	assert.Equal(t, "two", nic.IPConfigs[0].Name)
	checkRefused(t, errOnly(m.FindAzureNICIPConfig(ctx, "rg", "n", "x")), cerrors.NotFound,
		"ipConfiguration 'x' of network interface 'n' not found")
}
