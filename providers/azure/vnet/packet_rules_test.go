package vnet

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const rulesGroupPath = "/subscriptions/test-sub/resourceGroups/rg/providers/Microsoft.Network/"

// rulesNSG creates a network security group with the given rules and returns its
// ARM id.
func rulesNSG(t *testing.T, m *Mock, name string, rules ...driver.AzureNSGRule) string {
	t.Helper()

	sg, err := m.CreateSecurityGroup(t.Context(), driver.SecurityGroupConfig{
		Name: name, VPCID: createTestVPC(t, m), Tags: map[string]string{tagNSGName: name, tagNSGGroup: "rg"},
	})
	require.NoError(t, err)
	require.NoError(t, m.PutAzureNSGMetadata(t.Context(), sg.ID, driver.AzureNSGMetadata{SecurityRules: rules}))

	return rulesGroupPath + "networkSecurityGroups/" + name
}

func inboundRule(name string, priority int, access, port string) driver.AzureNSGRule {
	return driver.AzureNSGRule{
		Name: name, Priority: priority, Direction: "Inbound", Access: access, Protocol: "Tcp",
		SourceAddressPrefix: "*", SourcePortRange: "*", DestinationAddressPrefix: "*", DestinationPortRange: port,
	}
}

// rulesNIC puts an interface into a new subnet and returns what Attach makes of
// a VM with it, and the driver id of the subnet.
func rulesNIC(t *testing.T, m *Mock, nsgID string, asgs ...string) (*driver.Attachment, string) {
	t.Helper()

	network, err := m.CreateVPC(t.Context(), driver.VPCConfig{
		CIDRBlock: "10.1.0.0/16", Tags: map[string]string{armVNetNameTag: "net", armVNetRGTag: "rg"},
	})
	require.NoError(t, err)

	subnet, err := m.CreateSubnet(t.Context(), driver.SubnetConfig{
		VPCID: network.ID, CIDRBlock: "10.1.1.0/24", Tags: map[string]string{armSubnetNameTag: "a"},
	})
	require.NoError(t, err)

	cfg := dynamicConfig(rulesGroupPath+"virtualNetworks/net/subnets/a", "10.1.1.0/24")
	cfg.NetworkSecurityGroupID = nsgID
	cfg.IPConfigs[0].ASGIDs = asgs

	_, err = m.CreateOrUpdateNetworkInterface(t.Context(), "rg", "nic", cfg)
	require.NoError(t, err)

	a := &driver.Attachment{InstanceID: "vm", NetworkInterfaceIDs: []string{rulesGroupPath + "networkInterfaces/nic"}}
	require.NoError(t, m.Attach(t.Context(), a))

	return a, subnet.ID
}

func ruleIDs(rules []driver.PacketRule, egress bool) []int {
	var out []int

	for i := range rules {
		if rules[i].Egress == egress {
			out = append(out, rules[i].Priority)
		}
	}

	return out
}

func TestPacketRulesOfInterfaceAndSubnet(t *testing.T) {
	m := newTestMock()
	onNIC := rulesNSG(t, m, "nic-nsg", inboundRule("late", 300, "Deny", "22"), inboundRule("early", 200, "Allow", "80-90"))
	onSubnet := rulesNSG(t, m, "subnet-nsg", inboundRule("ssh", 100, "Allow", "22"))

	a, subnetID := rulesNIC(t, m, onNIC)
	assert.Equal(t, "10.1.1.4", a.PrivateIP)
	assert.Equal(t, subnetID, a.SubnetID)

	require.NoError(t, m.SetAzureSubnetNSG(t.Context(), subnetID, onSubnet))

	layers, err := m.PacketRules(t.Context(), a)
	require.NoError(t, err)
	require.Len(t, layers, 2)

	for _, l := range layers {
		assert.True(t, l.Stateful)
		assert.False(t, l.Final)
	}

	assert.Equal(t, []int{200, 300, 65000, 65001, 65500}, ruleIDs(layers[0].Rules, false))
	assert.Equal(t, []int{100, 65000, 65001, 65500}, ruleIDs(layers[1].Rules, false))
	assert.Equal(t, []int{65000, 65001, 65500}, ruleIDs(layers[1].Rules, true))

	first := layers[0].Rules[0]
	assert.Equal(t, onNIC, first.SourceID)
	assert.Equal(t, driver.PacketAllow, first.Action)
	assert.Equal(t, [2]int{80, 90}, [2]int{first.FromPort, first.ToPort})

	groups, err := m.ListAzureEffectiveNSGs(t.Context(), "rg", "nic")
	require.NoError(t, err)
	require.Len(t, groups, 2)
	assert.Empty(t, groups[0].SubnetID)
	assert.Equal(t, rulesGroupPath+"virtualNetworks/net/subnets/a", groups[1].SubnetID)

	require.NoError(t, m.SetAzureSubnetNSG(t.Context(), subnetID, ""))

	layers, err = m.PacketRules(t.Context(), a)
	require.NoError(t, err)
	assert.Len(t, layers, 1)

	require.Error(t, m.SetAzureSubnetNSG(t.Context(), "no-subnet", onSubnet))
}

// TestPacketRulesPeers: service tags, single addresses and application security
// groups become peers, and a rule for another destination does not apply.
func TestPacketRulesPeers(t *testing.T) {
	const asg = rulesGroupPath + "applicationSecurityGroups/Web"

	from := func(priority int, source string) driver.AzureNSGRule {
		r := inboundRule(source, priority, "Allow", "443")
		r.SourceAddressPrefix = source

		return r
	}

	toASG := inboundRule("to-asg", 140, "Allow", "443")
	toASG.DestinationAddressPrefix, toASG.DestinationASGs, toASG.SourceASGs = "", []string{asg}, []string{asg}

	elsewhere := inboundRule("elsewhere", 150, "Allow", "443")
	elsewhere.DestinationAddressPrefix = "10.1.9.0/24"

	lowSource := inboundRule("low-source", 160, "Allow", "443")
	lowSource.SourcePortRange = "1-1023"

	m := newTestMock()
	a, _ := rulesNIC(t, m, rulesNSG(t, m, "nsg",
		from(100, driver.AzureTagVirtualNetwork), from(110, "Internet"), from(120, "10.1.1.9"), from(130, "10.2.0.0/16"),
		toASG, elsewhere, lowSource), asg)

	layers, err := m.PacketRules(t.Context(), a)
	require.NoError(t, err)

	got := map[int][]driver.Peer{}
	for _, r := range layers[0].Rules {
		if r.Priority < 1000 {
			got[r.Priority] = r.Peers
		}
	}

	assert.Equal(t, map[int][]driver.Peer{
		100: {{CIDR: "10.1.0.0/16"}},
		110: {{Outside: "Internet"}},
		120: {{CIDR: "10.1.1.9/32"}},
		130: {{CIDR: "10.2.0.0/16"}},
		140: {{ApplicationSecurityGroupID: a.ApplicationSecurityGroupIDs[0]}},
	}, got)
}

func TestPacketRulesWithoutInterface(t *testing.T) {
	m := newTestMock()
	a := driver.Attachment{InstanceID: "vm", VPCID: "v", SubnetID: "s"}

	require.NoError(t, m.Attach(t.Context(), &a))
	assert.Equal(t, driver.Attachment{InstanceID: "vm", VPCID: "v", SubnetID: "s"}, a)

	layers, err := m.PacketRules(t.Context(), &a)
	require.NoError(t, err)
	assert.Empty(t, layers)
}

// TestRestoreMovesSubnetNSGTag: an older state holds the association in a tag.
func TestRestoreMovesSubnetNSGTag(t *testing.T) {
	m := newTestMock()

	network, err := m.CreateVPC(t.Context(), driver.VPCConfig{CIDRBlock: "10.1.0.0/16"})
	require.NoError(t, err)

	subnet, err := m.CreateSubnet(t.Context(), driver.SubnetConfig{
		VPCID: network.ID, CIDRBlock: "10.1.1.0/24", Tags: map[string]string{subnetNSGTag: "nsg-id", "env": "prod"},
	})
	require.NoError(t, err)

	seg, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	require.NoError(t, err)

	restored := New(config.NewOptions())
	require.NoError(t, restored.Restore(t.Context(), seg))

	got, err := restored.DescribeSubnets(t.Context(), []string{subnet.ID})
	require.NoError(t, err)
	assert.Equal(t, "nsg-id", got[0].NetworkSecurityGroupID)
	assert.Equal(t, map[string]string{"env": "prod"}, got[0].Tags)
}
