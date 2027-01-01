package vnet

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Two private link services of one group and name have an alias each: Azure
// keeps an alias unique.
func TestPrivateLinkAliasPerSubscription(t *testing.T) {
	m := New(config.NewOptions(config.WithAzureSubscriptions("sub-b")))
	pls := driver.AzurePrivateLinkService{ResourceGroup: "rg", Name: "pls", Location: "eastus"}

	a := m.PutAzurePrivateLinkService(context.Background(), pls)
	b := m.PutAzurePrivateLinkService(scope.WithSubscription(context.Background(), "sub-b"), pls)

	assert.NotEmpty(t, a.Alias)
	assert.NotEqual(t, a.Alias, b.Alias)
}

// The rules of a VM come from the interface its id names, not from one of the
// same group and name in the default subscription.
func TestPacketRulesOfASecondSubscription(t *testing.T) {
	m := New(config.NewOptions(config.WithAzureSubscriptions("sub-b")))

	for _, sub := range []string{m.opts.AccountID, "sub-b"} {
		ctx := scope.WithSubscription(context.Background(), sub)
		group := "/subscriptions/" + sub + "/resourceGroups/rg/providers/Microsoft.Network/"

		vnet, err := m.CreateVPC(ctx, driver.VPCConfig{
			CIDRBlock: "10.1.0.0/16", Tags: map[string]string{armVNetNameTag: "net", armVNetRGTag: "rg"},
		})
		require.NoError(t, err)

		_, err = m.CreateSubnet(ctx, driver.SubnetConfig{
			VPCID: vnet.ID, CIDRBlock: "10.1.1.0/24", Tags: map[string]string{armSubnetNameTag: "a"},
		})
		require.NoError(t, err)

		sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{
			Name: "nsg", VPCID: vnet.ID, Tags: map[string]string{tagNSGName: "nsg", tagNSGGroup: "rg"},
		})
		require.NoError(t, err)
		require.NoError(t, m.PutAzureNSGMetadata(ctx, sg.ID, driver.AzureNSGMetadata{
			SecurityRules: []driver.AzureNSGRule{inboundRule("ssh", 100, "Allow", "22")},
		}))

		cfg := dynamicConfig(group + "virtualNetworks/net/subnets/a")
		cfg.NetworkSecurityGroupID = group + "networkSecurityGroups/nsg"
		_, err = m.CreateOrUpdateNetworkInterface(ctx, "rg", "nic", cfg)
		require.NoError(t, err)
	}

	a := &driver.Attachment{InstanceID: "vm", NetworkInterfaceIDs: []string{
		"/subscriptions/sub-b/resourceGroups/rg/providers/Microsoft.Network/networkInterfaces/nic",
	}}
	require.NoError(t, m.Attach(context.Background(), a))

	layers, err := m.PacketRules(context.Background(), a)
	require.NoError(t, err)
	require.NotEmpty(t, layers)

	require.NotEmpty(t, layers[0].Rules)
	assert.Equal(t, "/subscriptions/sub-b/resourceGroups/rg/providers/Microsoft.Network/networkSecurityGroups/nsg", layers[0].Rules[0].SourceID)
}
