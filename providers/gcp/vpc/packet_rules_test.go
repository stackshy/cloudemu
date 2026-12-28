package vpc

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestPacketRulesOfFirewalls: a rule applies to the instances its target names,
// and the implied rules come last.
func TestPacketRulesOfFirewalls(t *testing.T) {
	m := newTestMock()

	network, err := m.CreateVPC(t.Context(), driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{NetworkNameTag: "net"}})
	require.NoError(t, err)

	insert := func(cfg driver.GCPFirewallConfig) {
		t.Helper()

		cfg.Network = "global/networks/net"
		_, err := m.InsertGCPFirewall(t.Context(), &cfg)
		require.NoError(t, err)
	}

	priority := 500
	web := []driver.GCPFirewallRule{{Protocol: "tcp", Ports: []string{"80", "8000-8010"}}}
	insert(driver.GCPFirewallConfig{Name: "allow-web", Allowed: web, SourceTags: []string{"lb"}, TargetTags: []string{"web"}})
	insert(driver.GCPFirewallConfig{Name: "deny-all", Priority: &priority, Denied: []driver.GCPFirewallRule{{Protocol: "all"}},
		SourceRanges: []string{"10.9.0.0/16"}})
	insert(driver.GCPFirewallConfig{Name: "for-db", Allowed: web, SourceRanges: []string{"0.0.0.0/0"}, TargetTags: []string{"db"}})

	layers, err := m.PacketRules(t.Context(), &driver.Attachment{VPCID: network.ID, PrivateIP: "10.0.0.2", NetworkTags: []string{"web"}})
	require.NoError(t, err)
	require.Len(t, layers, 2)

	for _, l := range layers {
		assert.True(t, l.Final)
		assert.True(t, l.Stateful)
	}

	rules := layers[0].Rules
	require.Len(t, rules, 3)
	assert.Equal(t, "deny-all", rules[0].SourceID)
	assert.Equal(t, driver.PacketDeny, rules[0].Action)
	assert.Equal(t, []driver.Peer{{NetworkTag: "lb"}}, rules[1].Peers)
	assert.Equal(t, [2]int{80, 80}, [2]int{rules[1].FromPort, rules[1].ToPort})
	assert.Equal(t, [2]int{8000, 8010}, [2]int{rules[2].FromPort, rules[2].ToPort})

	implied := layers[1].Rules
	require.Len(t, implied, 2)
	assert.Equal(t, driver.PacketDeny, implied[0].Action)
	assert.True(t, implied[1].Egress)
	assert.Equal(t, driver.PacketAllow, implied[1].Action)

	layers, err = m.PacketRules(t.Context(), &driver.Attachment{VPCID: "unknown"})
	require.NoError(t, err)
	assert.Empty(t, layers)
}

// TestPolicyNetworkContext: the network context of a policy rule narrows its
// peers, all instances, to the networks it names.
func TestPolicyNetworkContext(t *testing.T) {
	m := newTestMock()

	vpc := func(name string) string {
		v, err := m.CreateVPC(t.Context(), driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{NetworkNameTag: name}})
		require.NoError(t, err)

		return v.ID
	}

	own, other := vpc("net"), vpc("other")
	network := m.networkPathOf(own)
	key, ok := parseRef(network)
	require.True(t, ok)

	const any4 = "0.0.0.0/0"

	for match, want := range map[string]driver.Peer{
		`"srcNetworkContext":"INTERNET"`:     {Outside: "srcNetworkContext"},
		`"srcNetworkType":"INTERNET"`:        {Outside: "srcNetworkContext"},
		`"srcNetworkContext":"NON_INTERNET"`: {CIDR: any4},
		`"srcNetworkContext":"INTRA_VPC"`:    {CIDR: any4, VPCIDs: []string{own}},
		`"srcNetworkContext":"VPC_NETWORKS","srcNetworks":["` + m.networkPathOf(other) + `"]`: {CIDR: any4, VPCIDs: []string{other}},
		`"srcNetworkContext":"VPC_NETWORKS","srcNetworks":["global/networks/none"]`:           {Outside: "srcNetworkContext"},
	} {
		t.Run(match, func(t *testing.T) {
			policy := driver.GCPNetKey{Collection: ColFirewallPolicies, Project: key.Project, Scope: driver.GCPScopeGlobal, Name: "p"}
			require.NoError(t, m.PutGCPNetResource(t.Context(), policy, json.RawMessage(
				`{"name":"p","associations":[{"name":"a","attachmentTarget":"`+network+`"}],"rules":[{"priority":10,"action":"allow",`+
					`"direction":"INGRESS","match":{"srcIpRanges":["`+any4+`"],`+match+`,"layer4Configs":[{"ipProtocol":"tcp","ports":["22"]}]}}]}`)))

			layers, err := m.PacketRules(t.Context(), &driver.Attachment{VPCID: own, PrivateIP: "10.0.0.2"})
			require.NoError(t, err)

			i := slices.IndexFunc(layers, func(l driver.RuleLayer) bool { return l.Name == "firewall policy" })
			require.GreaterOrEqual(t, i, 0)
			require.Len(t, layers[i].Rules, 1)
			assert.Equal(t, []driver.Peer{want}, layers[i].Rules[0].Peers)
		})
	}
}
