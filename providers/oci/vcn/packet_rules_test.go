package vcn_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestPacketRulesUnion: network security groups and security lists are one
// layer, so any of them can allow a packet.
func TestPacketRulesUnion(t *testing.T) {
	m := newMock(t)

	network, err := m.CreateVPC(t.Context(), driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	nsg, err := m.CreateSecurityGroup(t.Context(), driver.SecurityGroupConfig{Name: "web", VPCID: network.ID})
	require.NoError(t, err)
	require.NoError(t, m.AddIngressRule(t.Context(), nsg.ID, driver.SecurityRule{
		Protocol: "6", FromPort: 80, ToPort: 80, CIDR: "0.0.0.0/0",
	}))

	list, err := m.CreateNetworkACL(t.Context(), network.ID, nil)
	require.NoError(t, err)
	require.NoError(t, m.AddNetworkACLRule(t.Context(), list.ID, &driver.NetworkACLRule{
		RuleNumber: 99, Protocol: "6", Action: "allow", CIDR: "0.0.0.0/0", FromPort: 443, ToPort: 443,
	}))

	layers, err := m.PacketRules(t.Context(), &driver.Attachment{SecurityGroupIDs: []string{nsg.ID, list.ID, "gone"}})
	require.NoError(t, err)
	require.Len(t, layers, 1)
	assert.True(t, layers[0].Stateful)

	open := map[int]string{}
	for _, r := range layers[0].Rules {
		if !r.Egress {
			open[r.FromPort] = r.Protocol
		}
	}

	assert.Equal(t, "tcp", open[80])
	assert.Equal(t, "tcp", open[443])
}
