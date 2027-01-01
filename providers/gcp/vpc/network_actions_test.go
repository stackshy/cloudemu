package vpc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func wantRefusal(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func newGCPNetwork(t *testing.T, m *Mock, n *driver.GCPNewNetwork) *driver.VPCInfo {
	t.Helper()

	cfg, err := m.NewNetworkGCP(t.Context(), n)
	requireNoError(t, err)

	v, err := m.CreateVPC(t.Context(), *cfg)
	requireNoError(t, err)

	return v
}

func newGCPSubnet(t *testing.T, m *Mock, s *driver.GCPNewSubnetwork) *driver.SubnetInfo {
	t.Helper()

	cfg, err := m.NewSubnetworkGCP(t.Context(), s)
	requireNoError(t, err)

	out, err := m.CreateSubnet(t.Context(), *cfg)
	requireNoError(t, err)

	return out
}

func TestNewNetworkGCPRefuses(t *testing.T) {
	m := newTestMock()
	v := newGCPNetwork(t, m, &driver.GCPNewNetwork{Name: "net"})

	for want, n := range map[string]*driver.GCPNewNetwork{
		"name required":               {},
		"field 'resource.name': 'Bad": {Name: "Bad"},
		"network net already exists":  {Name: "net"},
		"Must be between 1300 and":    {Name: "n", GCPNetworkSettings: driver.GCPNetworkSettings{MTU: 100}},
		"Must be REGIONAL or GLOBAL":  {Name: "n", GCPNetworkSettings: driver.GCPNetworkSettings{RoutingMode: "BAD"}},
	} {
		_, err := m.NewNetworkGCP(t.Context(), n)
		wantRefusal(t, err, want)
	}

	auto := true
	wantRefusal(t, m.CheckNetworkPatchGCP(t.Context(), v.ID, &driver.GCPNetworkSettings{AutoMode: &auto}), "use switchToCustomMode")
	wantRefusal(t, m.SwitchToCustomModeGCP(t.Context(), "net"), "not an auto mode network")
	wantRefusal(t, m.SwitchToCustomModeGCP(t.Context(), "none"), "network none not found")
}

func TestNewSubnetworkGCPChecksRanges(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	newGCPNetwork(t, m, &driver.GCPNewNetwork{Name: "net"})
	sub := newGCPSubnet(t, m, &driver.GCPNewSubnetwork{
		Name: "sub", Region: "us-central1", Network: "global/networks/net", IPCIDRRange: "10.10.0.0/24", Purpose: "PRIVATE",
		Secondary: []driver.GCPSecondaryRange{{RangeName: "pods", IPCIDRRange: "10.20.0.0/20"}},
	})

	for want, s := range map[string]*driver.GCPNewSubnetwork{
		"subnetwork sub already exists":     {Name: "sub"},
		"Invalid CIDR range":                {Name: "s", IPCIDRRange: "10.0.0.1/24"},
		"Must be ACTIVE or BACKUP":          {Name: "s", IPCIDRRange: "10.0.0.0/24", Role: "BAD"},
		"network none not found":            {Name: "s", IPCIDRRange: "10.0.0.0/24", Network: "none"},
		"conflicts with existing":           {Name: "s", IPCIDRRange: "10.10.0.0/16"},
		"Invalid secondary range name":      {Name: "s", IPCIDRRange: "10.0.0.0/24", Secondary: []driver.GCPSecondaryRange{{IPCIDRRange: "10.1.0.0/24"}}},
		"of the same subnetwork":            {Name: "s", IPCIDRRange: "10.0.0.0/24", Secondary: []driver.GCPSecondaryRange{{RangeName: "a", IPCIDRRange: "10.0.0.0/28"}}},
		"Invalid secondary IpCidrRange: 10": {Name: "s", IPCIDRRange: "10.0.0.0/24", Secondary: []driver.GCPSecondaryRange{{RangeName: "a", IPCIDRRange: "10.20.0.0/24"}}},
	} {
		s.Region = "us-central1"
		if s.Network == "" {
			s.Network = "global/networks/net"
		}

		_, err := m.NewSubnetworkGCP(ctx, s)
		wantRefusal(t, err, want)
	}

	wantRefusal(t, m.CheckSubnetworkExpansionGCP(ctx, sub.ID, "10.10.0.0/25"), "")
	requireNoError(t, m.CheckSubnetworkExpansionGCP(ctx, sub.ID, "10.10.0.0/20"))
	wantRefusal(t, m.CheckSubnetworkPatchGCP(ctx, sub.ID, "ACTIVE", nil), "proxy-only")

	requireNoError(t, m.CheckConnectorRangeGCP(ctx, "net", "10.99.0.0/28"))
	wantRefusal(t, m.CheckConnectorRangeGCP(ctx, "net", "10.10.0.0/28"), "conflicts with existing")
	wantRefusal(t, m.CheckConnectorRangeGCP(ctx, "none", ""), `network "none" was not found`)
}

func TestNewAddressGCPFillsDefaults(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	p := m.project(ctx)

	addr := &driver.GCPAddress{Project: p, Scope: driver.GCPScopeGlobal, Name: "a", Body: json.RawMessage(`{"name":"a"}`)}
	body, needsIP, err := m.NewAddressGCP(ctx, addr)
	requireNoError(t, err)

	var got map[string]any
	requireNoError(t, json.Unmarshal(body, &got))

	if needsIP || got["addressType"] != "EXTERNAL" || got["networkTier"] != "PREMIUM" || got["address"] == "" {
		t.Errorf("address = %v, want an external premium one with an IP", got)
	}

	again, _, err := m.NewAddressGCP(ctx, addr)
	requireNoError(t, err)

	if string(again) != string(body) {
		t.Errorf("the IP of an address changes: %s, then %s", body, again)
	}

	for body, want := range map[string]bool{
		`{"addressType":"INTERNAL"}`:                      true,
		`{"addressType":"INTERNAL","address":"10.0.0.9"}`: false,
		`{"addressType":"INTERNAL","subnetwork":"s"}`:     false,
	} {
		_, needsIP, err := m.NewAddressGCP(ctx, &driver.GCPAddress{Project: p, Scope: "us-central1", Name: "b", Body: json.RawMessage(body)})
		requireNoError(t, err)

		if needsIP != want {
			t.Errorf("needsIP of %s = %v, want %v", body, needsIP, want)
		}
	}

	// A VPC_PEERING range is global.
	_, needsIP, err = m.NewAddressGCP(ctx, &driver.GCPAddress{Project: p, Scope: driver.GCPScopeGlobal, Name: "b",
		Body: json.RawMessage(`{"purpose":"VPC_PEERING","network":"n","prefixLength":16}`)})
	requireNoError(t, err)

	if needsIP {
		t.Error("needsIP of a peering range = true, want false")
	}

	for want, body := range map[string]string{
		"must be a JSON object":            `null`,
		"Must be between 0 and 128":        `{"prefixLength":129}`,
		"Not a valid value for this field": `{"addressType":"BAD"}`,
		"'resource.network' not specified": `{"purpose":"VPC_PEERING"}`,
		"between 8 and 29":                 `{"purpose":"VPC_PEERING","network":"n","prefixLength":4}`,
	} {
		_, _, err := m.NewAddressGCP(ctx, &driver.GCPAddress{Project: p, Scope: driver.GCPScopeGlobal, Name: "b", Body: json.RawMessage(body)})
		wantRefusal(t, err, want)
	}
}

func TestCheckNewRouteAndRouterGCP(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	p := m.project(ctx)

	newGCPNetwork(t, m, &driver.GCPNewNetwork{Name: "net"})

	const good = `"name":"r","network":"global/networks/net","destRange":"192.168.0.0/24"`

	requireNoError(t, m.CheckNewRouteGCP(ctx, p, json.RawMessage(`{`+good+`,"nextHopIp":"10.0.0.1"}`)))

	for want, body := range map[string]string{
		"name required":                       `{}`,
		"Invalid IPv4 or IPv6 range":          `{"name":"r"}`,
		"Must be between 0 and 65535":         `{` + good + `,"priority":70000}`,
		"Exactly one of nextHopInstance":      `{` + good + `}`,
		"Invalid IP address":                  `{` + good + `,"nextHopIp":"x"}`,
		"'resource.network' not specified":    `{"name":"r","destRange":"0.0.0.0/0","nextHopIp":"10.0.0.1"}`,
		"network none not found":              `{"name":"r","network":"none","destRange":"0.0.0.0/0","nextHopIp":"10.0.0.1"}`,
		"/regions/r1/vpnTunnels/t' was not f": `{` + good + `,"nextHopVpnTunnel":"regions/r1/vpnTunnels/t"}`,
	} {
		wantRefusal(t, m.CheckNewRouteGCP(ctx, p, json.RawMessage(body)), want)
	}

	key := driver.GCPNetKey{Collection: driver.GCPColRouters, Project: p, Scope: "us-central1", Name: "router"}
	body := json.RawMessage(`{"name":"router","network":"global/networks/net","nats":[{"name":"n","udpIdleTimeoutSec":60}]}`)
	requireNoError(t, m.CheckNewRouterGCP(ctx, key, body))

	requireNoError(t, m.PutGCPNetResource(ctx, key, body))

	wantRefusal(t, m.CheckNewRouterGCP(ctx, key, body), "router router already exists")
	wantRefusal(t, m.CheckRouterGCP(ctx, json.RawMessage(`{}`)), "'resource.network' not specified")

	net, err := m.FindNetworkGCP(ctx, "net")
	requireNoError(t, err)
	wantRefusal(t, m.DeleteVPC(ctx, net.ID), "is already being used by 'projects/"+p+"/regions/us-central1/routers/router'")

	stored, err := m.GetGCPNetResource(ctx, key)
	requireNoError(t, err)

	if s := string(stored.Body); !strings.Contains(s, `"udpIdleTimeoutSec":60`) || !strings.Contains(s, `"tcpEstablishedIdleTimeoutSec":1200`) {
		t.Errorf("router = %s, want the sent timeout and the default of the others", s)
	}
}

func TestNewNetworkGCPRefusesLegacyAndUnknownOrder(t *testing.T) {
	m := newTestMock()

	_, err := m.NewNetworkGCP(t.Context(), &driver.GCPNewNetwork{Name: "n", IPv4Range: "10.0.0.0/8"})
	wantRefusal(t, err, "Legacy networks can no longer be created")

	first := driver.GCPNetworkSettings{FirewallPolicyOrder: "FIRST"}
	_, err = m.NewNetworkGCP(t.Context(), &driver.GCPNewNetwork{Name: "n", GCPNetworkSettings: first})
	wantRefusal(t, err, "resource.networkFirewallPolicyEnforcementOrder")

	v := newGCPNetwork(t, m, &driver.GCPNewNetwork{Name: "n"})
	wantRefusal(t, m.CheckNetworkPatchGCP(t.Context(), v.ID, &first), "resource.networkFirewallPolicyEnforcementOrder")
}

// TestNetworkSettingsForGoCallers: the settings of an insert are stored without
// a handler adding them.
func TestNetworkSettingsForGoCallers(t *testing.T) {
	v := newGCPNetwork(t, newTestMock(), &driver.GCPNewNetwork{
		Name: "n",
		GCPNetworkSettings: driver.GCPNetworkSettings{
			MTU: 1500, RoutingMode: "GLOBAL", FirewallPolicyOrder: "BEFORE_CLASSIC_FIREWALL",
		},
	})

	for key, want := range map[string]string{
		driver.GCPNetworkMTUTag: "1500", driver.GCPNetworkRoutingModeTag: "GLOBAL",
		driver.GCPNetworkFwOrderTag: "BEFORE_CLASSIC_FIREWALL",
	} {
		if got := v.Tags[key]; got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

// TestRouterNetworkProject: a router's network is looked up in the project the
// reference names.
func TestRouterNetworkProject(t *testing.T) {
	m := newTestMock()
	namedNetwork(t, m, "net")

	check := func(network string) error {
		key := driver.GCPNetKey{Collection: driver.GCPColRouters, Project: m.project(t.Context()), Scope: "us-central1", Name: "r"}

		return m.CheckNewRouterGCP(t.Context(), key, []byte(`{"network":"`+network+`"}`))
	}

	requireNoError(t, check("projects/test-project/global/networks/net"))
	wantRefusal(t, check("projects/other/global/networks/net"), "not found")
}

// TestPeeringCommonPeerOverlap: two networks with overlapping ranges cannot both
// peer with a third one, whichever side adds the peering last.
func TestPeeringCommonPeerOverlap(t *testing.T) {
	for _, hubLast := range []bool{true, false} {
		m := newTestMock()
		namedNetwork(t, m, "hub", "10.1.0.0/24")
		namedNetwork(t, m, "a", "10.2.0.0/24")
		namedNetwork(t, m, "b", "10.2.0.0/24")

		add := func(from, to string) error {
			return m.AddGCPPeering(t.Context(), "test-project", from, &driver.GCPNetworkPeering{Name: "to-" + to, Network: to})
		}

		requireNoError(t, add("hub", "a"))
		requireNoError(t, add("a", "hub"))

		first, last := "hub", "b"
		if hubLast {
			first, last = "b", "hub"
		}

		requireNoError(t, add(first, last))
		wantRefusal(t, add(last, first), "in an active peer (a)")
	}
}
