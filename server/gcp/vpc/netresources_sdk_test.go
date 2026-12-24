package vpc_test

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/proto"
)

func netClientOpts(ts *httptest.Server) []option.ClientOption {
	return []option.ClientOption{
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()),
	}
}

func mustDo(t *testing.T, what string, op *compute.Operation, err error) {
	t.Helper()

	if err == nil {
		err = op.Wait(context.Background())
	}

	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func TestSDKNetworkFirewallPolicy(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	c, err := compute.NewNetworkFirewallPoliciesRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	op, err := c.Insert(ctx, &computepb.InsertNetworkFirewallPolicyRequest{
		Project:                testProject,
		FirewallPolicyResource: &computepb.FirewallPolicy{Name: proto.String("pol"), Description: proto.String("d")},
	})
	mustDo(t, "insert", op, err)

	rule := &computepb.FirewallPolicyRule{
		Priority: proto.Int32(1000), Action: proto.String("allow"), Direction: proto.String("INGRESS"),
		Match: &computepb.FirewallPolicyRuleMatcher{
			SrcIpRanges:   []string{"10.0.0.0/8"},
			Layer4Configs: []*computepb.FirewallPolicyRuleMatcherLayer4Config{{IpProtocol: proto.String("tcp")}},
		},
		TargetResources: []string{"projects/" + testProject + "/global/networks/n1"},
	}
	add := &computepb.AddRuleNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol", FirewallPolicyRuleResource: rule,
	}
	op, err = c.AddRule(ctx, add)
	mustDo(t, "addRule", op, err)

	if _, err = c.AddRule(ctx, add); err == nil {
		t.Error("a duplicate priority was accepted")
	}

	got, err := c.GetRule(ctx, &computepb.GetRuleNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol", Priority: proto.Int32(1000),
	})
	if err != nil || got.GetAction() != "allow" || !strings.HasPrefix(got.GetTargetResources()[0], ts.URL) {
		t.Fatalf("getRule = %v, %v", got, err)
	}

	op, err = c.PatchRule(ctx, &computepb.PatchRuleNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol", Priority: proto.Int32(1000),
		FirewallPolicyRuleResource: &computepb.FirewallPolicyRule{Action: proto.String("deny")},
	})
	mustDo(t, "patchRule", op, err)

	op, err = c.AddAssociation(ctx, &computepb.AddAssociationNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol",
		FirewallPolicyAssociationResource: &computepb.FirewallPolicyAssociation{
			Name: proto.String("a1"), AttachmentTarget: proto.String("projects/" + testProject + "/global/networks/n1"),
		},
	})
	mustDo(t, "addAssociation", op, err)

	st, b := rawCall(t, ts, "GET", "global/networks/n1/getEffectiveFirewalls", "")
	wantCode(t, "effective", st, 200, b)

	if len(b["firewallPolicys"].([]any)) != 1 {
		t.Fatalf("effective firewalls = %v", b)
	}

	if _, err = c.Delete(ctx, &computepb.DeleteNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol",
	}); err == nil {
		t.Error("an associated policy was deleted")
	}

	st, b = rawCall(t, ts, "DELETE", "global/networks/n1", "")
	wantCode(t, "delete associated network", st, 400, b)

	op, err = c.RemoveAssociation(ctx, &computepb.RemoveAssociationNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol", Name: proto.String("a1"),
	})
	mustDo(t, "removeAssociation", op, err)

	op, err = c.RemoveRule(ctx, &computepb.RemoveRuleNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol", Priority: proto.Int32(1000),
	})
	mustDo(t, "removeRule", op, err)

	pol, err := c.Get(ctx, &computepb.GetNetworkFirewallPolicyRequest{Project: testProject, FirewallPolicy: "pol"})
	if err != nil || len(pol.GetRules()) != 4 || pol.GetFingerprint() == "" {
		t.Fatalf("policy = %v, %v", pol, err)
	}

	if _, err = c.Patch(ctx, &computepb.PatchNetworkFirewallPolicyRequest{
		Project: testProject, FirewallPolicy: "pol",
		FirewallPolicyResource: &computepb.FirewallPolicy{
			Fingerprint: proto.String("stale"), Description: proto.String("x"),
		},
	}); err == nil {
		t.Error("a stale fingerprint was accepted")
	}

	op, err = c.Delete(ctx, &computepb.DeleteNetworkFirewallPolicyRequest{Project: testProject, FirewallPolicy: "pol"})
	mustDo(t, "delete", op, err)
}

func TestSDKHierarchicalFirewallPolicy(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()

	c, err := compute.NewFirewallPoliciesRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	op, err := c.Insert(ctx, &computepb.InsertFirewallPolicyRequest{
		ParentId:               "organizations/123",
		FirewallPolicyResource: &computepb.FirewallPolicy{ShortName: proto.String("base")},
	})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}

	id := op.Proto().GetTargetId()
	name := strconv.FormatUint(id, 10)

	op, err = c.AddAssociation(ctx, &computepb.AddAssociationFirewallPolicyRequest{
		FirewallPolicy: name,
		FirewallPolicyAssociationResource: &computepb.FirewallPolicyAssociation{
			Name: proto.String("org"), AttachmentTarget: proto.String("organizations/123"),
		},
	})
	if err != nil {
		t.Fatalf("addAssociation: %v (%v)", err, op)
	}

	pol, err := c.Get(ctx, &computepb.GetFirewallPolicyRequest{FirewallPolicy: name})
	if err != nil || pol.GetParent() != "organizations/123" || len(pol.GetAssociations()) != 1 {
		t.Fatalf("get = %v, %v", pol, err)
	}

	list, err := c.ListAssociations(ctx, &computepb.ListAssociationsFirewallPolicyRequest{
		TargetResource: proto.String("organizations/123"),
	})
	if err != nil || len(list.GetAssociations()) != 1 {
		t.Fatalf("listAssociations = %v, %v", list, err)
	}

	if _, err = c.Insert(ctx, &computepb.InsertFirewallPolicyRequest{
		ParentId:               "organizations/123",
		FirewallPolicyResource: &computepb.FirewallPolicy{ShortName: proto.String("base")},
	}); err == nil {
		t.Error("a duplicate short name was accepted")
	}
}

func TestSDKHAVPN(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	st, b := rawCall(t, ts, "POST", "regions/us-central1/routers",
		`{"name":"rt","network":"global/networks/n1","bgp":{"asn":64514}}`)
	wantCode(t, "router", st, 200, b)

	gws, err := compute.NewVpnGatewaysRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	ext, err := compute.NewExternalVpnGatewaysRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	tunnels, err := compute.NewVpnTunnelsRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	op, err := gws.Insert(ctx, &computepb.InsertVpnGatewayRequest{
		Project: testProject, Region: testRegion,
		VpnGatewayResource: &computepb.VpnGateway{Name: proto.String("gw"), Network: proto.String("global/networks/n1")},
	})
	mustDo(t, "gateway", op, err)

	op, err = ext.Insert(ctx, &computepb.InsertExternalVpnGatewayRequest{
		Project: testProject,
		ExternalVpnGatewayResource: &computepb.ExternalVpnGateway{
			Name: proto.String("peer"), RedundancyType: proto.String("SINGLE_IP_INTERNALLY_REDUNDANT"),
			Interfaces: []*computepb.ExternalVpnGatewayInterface{{Id: proto.Uint32(0), IpAddress: proto.String("198.51.100.7")}},
		},
	})
	mustDo(t, "external gateway", op, err)

	op, err = tunnels.Insert(ctx, &computepb.InsertVpnTunnelRequest{
		Project: testProject, Region: testRegion,
		VpnTunnelResource: &computepb.VpnTunnel{
			Name: proto.String("t1"), VpnGateway: proto.String("gw"), PeerExternalGateway: proto.String("peer"),
			PeerExternalGatewayInterface: proto.Int32(0), Router: proto.String("rt"), SharedSecret: proto.String("s3cret"),
			VpnGatewayInterface: proto.Int32(0),
		},
	})
	mustDo(t, "tunnel", op, err)

	tun, err := tunnels.Get(ctx, &computepb.GetVpnTunnelRequest{Project: testProject, Region: testRegion, VpnTunnel: "t1"})
	if err != nil || tun.GetSharedSecret() == "s3cret" || tun.GetSharedSecretHash() == "" || tun.GetIkeVersion() != 2 {
		t.Fatalf("tunnel = %v, %v", tun, err)
	}

	status, err := gws.GetStatus(ctx, &computepb.GetStatusVpnGatewayRequest{
		Project: testProject, Region: testRegion, VpnGateway: "gw",
	})
	if err != nil || len(status.GetResult().GetVpnConnections()) != 1 {
		t.Fatalf("status = %v, %v", status, err)
	}

	gw, err := gws.Get(ctx, &computepb.GetVpnGatewayRequest{Project: testProject, Region: testRegion, VpnGateway: "gw"})
	if err != nil || len(gw.GetVpnInterfaces()) != 2 || gw.GetStackType() != "IPV4_ONLY" {
		t.Fatalf("gateway = %v, %v", gw, err)
	}

	op, err = gws.SetLabels(ctx, &computepb.SetLabelsVpnGatewayRequest{
		Project: testProject, Region: testRegion, Resource: "gw",
		RegionSetLabelsRequestResource: &computepb.RegionSetLabelsRequest{
			LabelFingerprint: gw.LabelFingerprint, Labels: map[string]string{"env": "dev"},
		},
	})
	mustDo(t, "setLabels", op, err)

	for _, path := range []string{"regions/us-central1/vpnGateways/gw", "regions/us-central1/routers/rt"} {
		st, b = rawCall(t, ts, "DELETE", path, "")
		wantCode(t, "delete in use "+path, st, 400, b)
	}

	st, b = rawCall(t, ts, "DELETE", "global/networks/n1", "")
	wantCode(t, "delete network with gateway", st, 400, b)

	st, b = rawCall(t, ts, "POST", "global/routes",
		`{"name":"viat","network":"global/networks/n1","destRange":"10.9.0.0/24",`+
			`"nextHopVpnTunnel":"regions/us-central1/vpnTunnels/ghost"}`)
	wantCode(t, "route to a missing tunnel", st, 404, b)

	for _, path := range []string{
		"regions/us-central1/vpnTunnels/t1", "regions/us-central1/vpnGateways/gw",
		"global/externalVpnGateways/peer", "regions/us-central1/routers/rt", "global/networks/n1",
	} {
		st, b = rawCall(t, ts, "DELETE", path, "")
		wantCode(t, "delete "+path, st, 200, b)
	}
}

func TestSDKInterconnectAndMirroringAndPrefixes(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	steps := []struct {
		what, method, path, body string
		status                   int
	}{
		{"router", "POST", "regions/us-central1/routers", `{"name":"rt","network":"global/networks/n1"}`, 200},
		{"interconnect", "POST", "global/interconnects", `{"name":"ic","interconnectType":"DEDICATED",` +
			`"linkType":"LINK_TYPE_ETHERNET_10G_LR","requestedLinkCount":1}`, 200},
		{"attachment", "POST", "regions/us-central1/interconnectAttachments",
			`{"name":"at","router":"rt","interconnect":"ic"}`, 200},
		{"partner", "POST", "regions/us-central1/interconnectAttachments",
			`{"name":"pa","router":"rt","type":"PARTNER","edgeAvailabilityDomain":"AVAILABILITY_DOMAIN_2"}`, 200},
		{"dedicated without interconnect", "POST", "regions/us-central1/interconnectAttachments",
			`{"name":"bad","router":"rt"}`, 400},
		{"delete used interconnect", "DELETE", "global/interconnects/ic", "", 400},
		{"subnet", "POST", "regions/us-central1/subnetworks",
			`{"name":"s1","network":"global/networks/n1","ipCidrRange":"10.0.0.0/24"}`, 200},
		{"mirroring", "POST", "regions/us-central1/packetMirrorings", `{"name":"pm",` +
			`"network":{"url":"global/networks/n1"},"collectorIlb":{"url":"regions/us-central1/forwardingRules/c"},` +
			`"mirroredResources":{"subnetworks":[{"url":"s1"}]}}`, 200},
		{"mirroring nothing", "POST", "regions/us-central1/packetMirrorings", `{"name":"pm2",` +
			`"network":{"url":"global/networks/n1"},"collectorIlb":{"url":"c"}}`, 400},
		{"mirroring patch", "PATCH", "regions/us-central1/packetMirrorings/pm", `{"priority":10}`, 200},
		{"mirroring network is fixed", "PATCH", "regions/us-central1/packetMirrorings/pm",
			`{"network":{"url":"global/networks/other"}}`, 400},
		{"advertised", "POST", "global/publicAdvertisedPrefixes", `{"name":"pap","ipCidrRange":"203.0.113.0/24"}`, 200},
		{"delegated", "POST", "regions/us-central1/publicDelegatedPrefixes",
			`{"name":"pdp","ipCidrRange":"203.0.113.0/28","parentPrefix":"pap"}`, 200},
		{"outside parent", "POST", "regions/us-central1/publicDelegatedPrefixes",
			`{"name":"pdp2","ipCidrRange":"198.51.100.0/28","parentPrefix":"pap"}`, 400},
		{"delete used prefix", "DELETE", "global/publicAdvertisedPrefixes/pap", "", 400},
		{"withdraw", "POST", "global/publicAdvertisedPrefixes/pap/withdraw", "", 200},
		{"list", "GET", "aggregated/interconnectAttachments", "", 200},
	}

	for _, s := range steps {
		st, b := rawCall(t, ts, s.method, s.path, s.body)
		if st != s.status {
			t.Fatalf("%s: status %d want %d: %s", s.what, st, s.status, errMessage(b))
		}
	}

	st, b := rawCall(t, ts, "GET", "global/interconnects/ic", "")
	wantCode(t, "get interconnect", st, 200, b)

	if len(b["interconnectAttachments"].([]any)) != 1 {
		t.Errorf("interconnect attachments = %v", b["interconnectAttachments"])
	}

	st, b = rawCall(t, ts, "GET", "regions/us-central1/interconnectAttachments/pa", "")
	wantCode(t, "get partner", st, 200, b)

	if key, _ := b["pairingKey"].(string); !strings.HasSuffix(key, "/us-central1/2") {
		t.Errorf("pairingKey = %q", key)
	}
}

// A subnetwork may not be carved out of a range already reserved for private
// services access.
func TestSubnetInsidePeeringRangeRejected(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	st, b := rawCall(t, ts, "POST", "global/addresses",
		`{"name":"psa","purpose":"VPC_PEERING","addressType":"INTERNAL","prefixLength":16,"address":"10.20.0.0",`+
			`"network":"global/networks/n1"}`)
	wantCode(t, "range", st, 200, b)

	st, b = rawCall(t, ts, "POST", "regions/us-central1/subnetworks",
		`{"name":"s1","network":"global/networks/n1","ipCidrRange":"10.20.4.0/24"}`)
	wantCode(t, "overlapping subnet", st, 400, b)
}

// A router patched with a null list entry, as Terraform sends once a BGP
// peer's MD5 key is removed, is served without it.
func TestRouterDropsNullListEntries(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	st, b := rawCall(t, ts, "POST", "regions/us-central1/routers", `{"name":"rt","network":"global/networks/n1"}`)
	wantCode(t, "router", st, 200, b)

	st, b = rawCall(t, ts, "PATCH", "regions/us-central1/routers/rt", `{"md5AuthenticationKeys":[null],`+
		`"bgpPeers":[{"name":"p","peerIpAddress":"169.254.0.2","advertisedRoutePriority":null,"customLearnedIpRanges":[null]}]}`)
	wantCode(t, "patch", st, 200, b)

	c, err := compute.NewRoutersRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	rt, err := c.Get(ctx, &computepb.GetRouterRequest{Project: testProject, Region: testRegion, Router: "rt"})
	if err != nil {
		t.Fatal(err)
	}

	if len(rt.GetMd5AuthenticationKeys()) != 0 || len(rt.GetBgpPeers()) != 1 || len(rt.GetBgpPeers()[0].GetCustomLearnedIpRanges()) != 0 {
		t.Errorf("router = %v", rt)
	}
}

// An interconnect sent back as read, with its output-only attachment list,
// patches cleanly.
func TestInterconnectPatchAsRead(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	for _, s := range [][3]string{
		{"POST", "regions/us-central1/routers", `{"name":"rt","network":"global/networks/n1"}`},
		{"POST", "global/interconnects", `{"name":"ic","interconnectType":"DEDICATED",` +
			`"linkType":"LINK_TYPE_ETHERNET_10G_LR","requestedLinkCount":1}`},
		{"POST", "regions/us-central1/interconnectAttachments", `{"name":"at","router":"rt","interconnect":"ic"}`},
	} {
		st, b := rawCall(t, ts, s[0], s[1], s[2])
		wantCode(t, s[1], st, 200, b)
	}

	c, err := compute.NewInterconnectsRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	ic, err := c.Get(ctx, &computepb.GetInterconnectRequest{Project: testProject, Interconnect: "ic"})
	if err != nil || len(ic.GetInterconnectAttachments()) != 1 {
		t.Fatalf("get = %v, %v", ic, err)
	}

	ic.Description = proto.String("changed")

	op, err := c.Patch(ctx, &computepb.PatchInterconnectRequest{
		Project: testProject, Interconnect: "ic", InterconnectResource: ic,
	})
	mustDo(t, "patch as read", op, err)

	ic.RequestedLinkCount = proto.Int32(500)

	if _, err = c.Patch(ctx, &computepb.PatchInterconnectRequest{
		Project: testProject, Interconnect: "ic", InterconnectResource: ic,
	}); err == nil {
		t.Error("requestedLinkCount 500 was accepted")
	}
}

// TestFirewallPolicyRuleMatchValidation sends malformed match blocks to every
// verb that writes a policy rule: ranges must be CIDR and ports must be a port
// number or an ascending range of them.
func TestFirewallPolicyRuleMatchValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/firewallPolicies", `{"name":"pol"}`)
	wantCode(t, "insert policy", st, 200, b)

	rule := func(priority, match string) string {
		return `{"priority":` + priority + `,"direction":"INGRESS","action":"allow","match":{` + match + `}}`
	}
	ports := func(p string) string {
		return `"layer4Configs":[{"ipProtocol":"tcp"},{"ipProtocol":"tcp","ports":[` + p + `]}]`
	}
	ranges := func(field, r string) string {
		return `"` + field + `":[` + r + `],"layer4Configs":[{"ipProtocol":"all"}]`
	}

	const portField = "'resource.match.layer4Configs[1].ports[0]': "

	bad := []struct{ match, want string }{
		{ranges("srcIpRanges", `"not-a-cidr"`), "'resource.match.srcIpRanges[0]': 'not-a-cidr'"},
		{ranges("srcIpRanges", `"10.0.0.0/8","10.0.0.0/33"`), "'resource.match.srcIpRanges[1]': '10.0.0.0/33'"},
		{ranges("destIpRanges", `"300.0.0.0/8"`), "'resource.match.destIpRanges[0]': '300.0.0.0/8'"},
		{ports(`"99999"`), portField + "'99999'"},
		{ports(`"-1"`), portField + "'-1'"},
		{ports(`"http"`), portField + "'http'"},
		{ports(`""`), portField + "''"},
		{ports(`"90-80"`), portField + "'90-80'"},
		{ports(`"80-65536"`), portField + "'80-65536'"},
		{ports(`"80-90-100"`), portField + "'80-90-100'"},
	}

	for _, c := range bad {
		for _, verb := range []string{"addRule", "addPacketMirroringRule"} {
			body := rule("100", c.match)
			if verb != "addRule" {
				body = strings.Replace(body, `"allow"`, `"mirror"`, 1)
			}

			st, b := rawCall(t, ts, "POST", "global/firewallPolicies/pol/"+verb, body)
			if st != 400 || !strings.Contains(errMessage(b), c.want) {
				t.Errorf("%s %s: status %d msg %q, want 400 naming %s", verb, c.match, st, errMessage(b), c.want)
			}
		}
	}

	good := []string{
		ranges("srcIpRanges", `"0.0.0.0/0","192.0.2.7/32"`), ranges("srcIpRanges", `"2001:db8::/32"`),
		ports(`"0"`), ports(`"22","80-90","65535"`), ports(`"0-65535"`),
	}

	for i, match := range good {
		st, b := rawCall(t, ts, "POST", "global/firewallPolicies/pol/addRule", rule(strconv.Itoa(200+i), match))
		wantCode(t, match, st, 200, b)
	}

	st, b = rawCall(t, ts, "POST", "global/firewallPolicies/pol/patchRule?priority=200", `{"match":{`+bad[0].match+`}}`)
	wantCode(t, "patchRule with a bad range", st, 400, b)

	st, b = rawCall(t, ts, "GET", "global/firewallPolicies/pol/getRule?priority=200", "")
	wantCode(t, "getRule", st, 200, b)

	if got := b["match"].(map[string]any)["srcIpRanges"].([]any)[0]; got != "0.0.0.0/0" {
		t.Errorf("srcIpRanges after a rejected patch = %v, want the original", got)
	}
}
