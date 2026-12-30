package vpc

import (
	"context"
	"encoding/json"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	tProject = "test-project"
	tRegion  = "us-central1"
	tNetwork = "projects/" + tProject + "/global/networks/n1"
)

// netFixture is a mock with network n1, subnet s1 in us-central1 and a Cloud
// Router rt on n1.
func netFixture(t *testing.T) *Mock {
	t.Helper()

	ctx := context.Background()
	m := newTestMock()

	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/8", Tags: map[string]string{NetworkNameTag: "n1"}})
	requireNoError(t, err)

	_, err = m.CreateSubnet(ctx, driver.SubnetConfig{
		VPCID: v.ID, CIDRBlock: "10.1.0.0/24", AvailabilityZone: tRegion,
		Tags: map[string]string{subnetNameTag: "s1"},
	})
	requireNoError(t, err)

	requireNoError(t, m.PutGCPNetResource(ctx, regional(ColRouters, "rt"),
		json.RawMessage(`{"name":"rt","network":"`+tNetwork+`"}`)))

	return m
}

func regional(collection, name string) driver.GCPNetKey {
	return driver.GCPNetKey{Collection: collection, Project: tProject, Scope: tRegion, Name: name}
}

func global(collection, name string) driver.GCPNetKey {
	return driver.GCPNetKey{Collection: collection, Project: tProject, Scope: driver.GCPScopeGlobal, Name: name}
}

func mustCreate(t *testing.T, m *Mock, key driver.GCPNetKey, body string) map[string]any {
	t.Helper()

	rec, err := m.CreateGCPNetResource(context.Background(), key, json.RawMessage(body))
	if err != nil {
		t.Fatalf("create %s/%s: %v", key.Collection, key.Name, err)
	}

	obj, err := decodeObject(rec.Body)
	requireNoError(t, err)

	return obj
}

func mustGet(t *testing.T, m *Mock, key driver.GCPNetKey) map[string]any {
	t.Helper()

	rec, err := m.GetGCPNetResource(context.Background(), key)
	requireNoError(t, err)

	obj, err := decodeObject(rec.Body)
	requireNoError(t, err)

	return obj
}

func wantCode(t *testing.T, what string, err error, code cerrors.Code) {
	t.Helper()

	if cerrors.GetCode(err) != code {
		t.Errorf("%s: err = %v, want %v", what, err, code)
	}
}

// wantReason checks a failed precondition and its documented reason.
func wantReason(t *testing.T, what string, err error, reason string) {
	t.Helper()
	wantCode(t, what, err, cerrors.FailedPrecondition)

	if got := cerrors.ReasonOf(err); got != reason {
		t.Errorf("%s: reason %q, want %s", what, got, reason)
	}
}

func TestFirewallPolicyRules(t *testing.T) {
	ctx := context.Background()
	m := netFixture(t)
	pol := global(ColFirewallPolicies, "pol")
	mustCreate(t, m, pol, `{"description":"d"}`)

	rule := func(p int, action string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{
			"priority": p, "action": action,
			"match":           map[string]any{"layer4Configs": []any{map[string]any{"ipProtocol": "tcp"}}},
			"targetResources": []any{"global/networks/n1"},
		})

		return b
	}

	ref := func(p int64) driver.GCPPolicyRuleRef { return driver.GCPPolicyRuleRef{Policy: pol, Priority: p} }

	requireNoError(t, m.AddGCPPolicyRule(ctx, ref(0), rule(100, "allow")))
	requireNoError(t, m.AddGCPPolicyRule(ctx, ref(0), rule(200, "allow")))
	wantCode(t, "duplicate priority", m.AddGCPPolicyRule(ctx, ref(0), rule(200, "deny")), cerrors.InvalidArgument)
	wantCode(t, "bad action", m.AddGCPPolicyRule(ctx, ref(0), rule(300, "maybe")), cerrors.InvalidArgument)
	wantCode(t, "no layer4", m.AddGCPPolicyRule(ctx, ref(0), json.RawMessage(`{"priority":5,"action":"allow"}`)),
		cerrors.InvalidArgument)
	wantCode(t, "unknown target", m.AddGCPPolicyRule(ctx, ref(0),
		json.RawMessage(`{"priority":6,"action":"allow","match":{"layer4Configs":[{"ipProtocol":"all"}]},`+
			`"targetResources":["global/networks/ghost"]}`)), cerrors.NotFound)

	wantCode(t, "patch onto a taken priority",
		m.PatchGCPPolicyRule(ctx, ref(100), json.RawMessage(`{"priority":200,"action":"deny"}`)), cerrors.InvalidArgument)
	wantCode(t, "patch onto a predefined priority",
		m.PatchGCPPolicyRule(ctx, ref(100), json.RawMessage(`{"priority":2147483647}`)), cerrors.InvalidArgument)
	requireNoError(t, m.PatchGCPPolicyRule(ctx, ref(100), json.RawMessage(`{"priority":150,"action":"deny"}`)))
	wantCode(t, "patch predefined", m.PatchGCPPolicyRule(ctx, ref(firstDefaultPriority), json.RawMessage(`{}`)),
		cerrors.InvalidArgument)

	got, err := m.GetGCPPolicyRule(ctx, ref(150))
	requireNoError(t, err)

	var r map[string]any
	requireNoError(t, json.Unmarshal(got, &r))

	if r["action"] != "deny" || list(r, "targetResources")[0] != tNetwork {
		t.Errorf("patched rule = %v", r)
	}

	_, err = m.GetGCPPolicyRule(ctx, ref(100))
	wantCode(t, "old priority", err, cerrors.InvalidArgument)

	if rules := list(mustGet(t, m, pol), fieldRules); len(rules) != 6 {
		t.Errorf("rules = %d, want 6", len(rules))
	}

	requireNoError(t, m.RemoveGCPPolicyRule(ctx, ref(150)))
	wantCode(t, "remove missing", m.RemoveGCPPolicyRule(ctx, ref(150)), cerrors.InvalidArgument)

	clone := global(ColFirewallPolicies, "clone")
	mustCreate(t, m, clone, `{}`)
	requireNoError(t, m.CloneGCPPolicyRules(ctx, clone, pol))

	if rules := list(mustGet(t, m, clone), fieldRules); len(rules) != 5 {
		t.Errorf("cloned rules = %d, want 5", len(rules))
	}

	mirror := driver.GCPPolicyRuleRef{Policy: pol, Mirroring: true}
	requireNoError(t, m.AddGCPPolicyRule(ctx, mirror, json.RawMessage(
		`{"priority":10,"action":"mirror","match":{"layer4Configs":[{"ipProtocol":"all"}]}}`)))
	wantCode(t, "mirroring allow", m.AddGCPPolicyRule(ctx, mirror, json.RawMessage(
		`{"priority":11,"action":"allow","match":{"layer4Configs":[{"ipProtocol":"all"}]}}`)), cerrors.InvalidArgument)
}

func TestFirewallPolicyAssociations(t *testing.T) {
	ctx := context.Background()
	m := netFixture(t)
	a, b := global(ColFirewallPolicies, "a"), global(ColFirewallPolicies, "b")
	mustCreate(t, m, a, `{}`)
	mustCreate(t, m, b, `{}`)

	assoc := json.RawMessage(`{"name":"x","attachmentTarget":"global/networks/n1"}`)
	requireNoError(t, m.AddGCPPolicyAssociation(ctx, a, assoc, false))
	wantCode(t, "same name", m.AddGCPPolicyAssociation(ctx, a, assoc, false), cerrors.AlreadyExists)
	wantCode(t, "no name", m.AddGCPPolicyAssociation(ctx, a, json.RawMessage(`{}`), false), cerrors.InvalidArgument)
	wantCode(t, "target taken", m.AddGCPPolicyAssociation(ctx, b, assoc, false), cerrors.InvalidArgument)
	wantCode(t, "missing network", m.AddGCPPolicyAssociation(ctx, b,
		json.RawMessage(`{"name":"y","attachmentTarget":"global/networks/ghost"}`), false), cerrors.NotFound)

	eff, err := m.GCPEffectivePolicies(ctx, tNetwork, "")
	requireNoError(t, err)

	if len(eff) != 1 {
		t.Fatalf("effective = %d, want 1", len(eff))
	}

	if user := m.GCPNetworkUser(ctx, tNetwork); user == "" {
		t.Error("an associated network has no user")
	}

	wantReason(t, "delete associated", m.DeleteGCPNetResource(ctx, a), driver.GCPReasonResourceInUse)

	requireNoError(t, m.AddGCPPolicyAssociation(ctx, b, assoc, true))

	_, err = m.GetGCPPolicyAssociation(ctx, a, "x")
	wantCode(t, "replaced association", err, cerrors.NotFound)

	got, err := m.GetGCPPolicyAssociation(ctx, b, "x")
	requireNoError(t, err)

	if len(got) == 0 {
		t.Error("empty association")
	}

	requireNoError(t, m.RemoveGCPPolicyAssociation(ctx, b, "x"))
	wantCode(t, "remove twice", m.RemoveGCPPolicyAssociation(ctx, b, "x"), cerrors.NotFound)
	requireNoError(t, m.DeleteGCPNetResource(ctx, a))
	wantCode(t, "get deleted", func() error { _, e := m.GetGCPNetResource(ctx, a); return e }(), cerrors.NotFound)
}

func TestHierarchicalFirewallPolicy(t *testing.T) {
	ctx := context.Background()
	m := netFixture(t)
	org := driver.GCPNetKey{Collection: ColFirewallPolicies, Scope: driver.GCPScopeOrganization}

	rec, err := m.CreateGCPNetResource(ctx, org, json.RawMessage(`{"parent":"organizations/1","shortName":"p"}`))
	requireNoError(t, err)

	_, err = m.CreateGCPNetResource(ctx, org, json.RawMessage(`{"parent":"organizations/1","shortName":"p"}`))
	wantCode(t, "same short name", err, cerrors.AlreadyExists)

	_, err = m.CreateGCPNetResource(ctx, org, json.RawMessage(`{"parent":"projects/1","shortName":"q"}`))
	wantCode(t, "bad parent", err, cerrors.InvalidArgument)

	_, err = m.CreateGCPNetResource(ctx, org, json.RawMessage(`{"parent":"folders/2"}`))
	wantCode(t, "no short name", err, cerrors.InvalidArgument)

	key := rec.GCPNetKey
	requireNoError(t, m.AddGCPPolicyAssociation(ctx, key, json.RawMessage(`{"name":"o","attachmentTarget":"folders/7"}`), false))
	wantCode(t, "bad target", m.AddGCPPolicyAssociation(ctx, key,
		json.RawMessage(`{"name":"o2","attachmentTarget":"global/networks/n1"}`), false), cerrors.InvalidArgument)

	assocs, err := m.ListGCPPolicyAssociations(ctx, "folders/7")
	requireNoError(t, err)

	if len(assocs) != 1 {
		t.Errorf("associations on folders/7 = %d", len(assocs))
	}

	requireNoError(t, m.MoveGCPFirewallPolicy(ctx, key, "folders/9"))
	wantCode(t, "move bad parent", m.MoveGCPFirewallPolicy(ctx, key, "nowhere"), cerrors.InvalidArgument)
	wantCode(t, "move project policy", m.MoveGCPFirewallPolicy(ctx, global(ColFirewallPolicies, "x"), "folders/1"),
		cerrors.NotFound)

	if got := mustGet(t, m, key); got[fieldParent] != "folders/9" {
		t.Errorf("parent = %v", got[fieldParent])
	}
}

func vpnFixture(t *testing.T) *Mock {
	t.Helper()

	m := netFixture(t)
	mustCreate(t, m, regional(ColVPNGateways, "gw"), `{"network":"global/networks/n1"}`)
	mustCreate(t, m, global(ColExternalGateways, "peer"), `{"redundancyType":"TWO_IPS_REDUNDANCY",`+
		`"interfaces":[{"id":0,"ipAddress":"198.51.100.1"},{"id":1,"ipAddress":"198.51.100.2"}]}`)

	return m
}

func tunnelBody(iface int) string {
	b, _ := json.Marshal(map[string]any{
		"vpnGateway": "gw", "vpnGatewayInterface": iface, "peerExternalGateway": "peer",
		"peerExternalGatewayInterface": iface, "router": "rt", "sharedSecret": "s",
	})

	return string(b)
}

func TestVPNRules(t *testing.T) {
	ctx := context.Background()
	m := vpnFixture(t)

	bad := map[string]string{
		"external count":   `{"redundancyType":"TWO_IPS_REDUNDANCY","interfaces":[{"id":0,"ipAddress":"198.51.100.1"}]}`,
		"external ip":      `{"interfaces":[{"id":0,"ipAddress":"nope"}]}`,
		"external dup id":  `{"interfaces":[{"id":0,"ipAddress":"198.51.100.1"},{"id":0,"ipAddress":"198.51.100.2"}]}`,
		"external redund.": `{"redundancyType":"MANY"}`,
	}
	for what, body := range bad {
		_, err := m.CreateGCPNetResource(ctx, global(ColExternalGateways, "x"), json.RawMessage(body))
		wantCode(t, what, err, cerrors.InvalidArgument)
	}

	_, err := m.CreateGCPNetResource(ctx, regional(ColVPNGateways, "g2"), json.RawMessage(`{"network":"ghost"}`))
	wantCode(t, "gateway on missing network", err, cerrors.NotFound)

	_, err = m.CreateGCPNetResource(ctx, regional(ColVPNGateways, "g3"),
		json.RawMessage(`{"network":"global/networks/n1","stackType":"BOGUS"}`))
	wantCode(t, "gateway stack type", err, cerrors.InvalidArgument)

	_, err = m.CreateGCPNetResource(ctx, regional(ColVPNGateways, "g4"),
		json.RawMessage(`{"network":"global/networks/n1","vpnInterfaces":[{}]}`))
	wantCode(t, "one interface", err, cerrors.InvalidArgument)

	tunnelErrs := map[string]string{
		"no gateway":    `{"sharedSecret":"s"}`,
		"two peers":     `{"sharedSecret":"s","vpnGateway":"gw","peerGcpGateway":"gw","peerExternalGateway":"peer","router":"rt"}`,
		"bad interface": `{"sharedSecret":"s","vpnGateway":"gw","vpnGatewayInterface":3,"peerGcpGateway":"gw","router":"rt"}`,
		"peer iface": `{"sharedSecret":"s","vpnGateway":"gw","peerExternalGateway":"peer",` +
			`"peerExternalGatewayInterface":7,"router":"rt"}`,
		"no router": `{"sharedSecret":"s","vpnGateway":"gw","peerGcpGateway":"gw"}`,
	}
	for what, body := range tunnelErrs {
		_, err = m.CreateGCPNetResource(ctx, regional(ColVPNTunnels, "bad"), json.RawMessage(body))
		wantCode(t, what, err, cerrors.InvalidArgument)
	}

	tun := mustCreate(t, m, regional(ColVPNTunnels, "t0"), tunnelBody(0))
	if tun[fieldSharedSecret] != maskedSecret || tun["sharedSecretHash"] == "" || tun[fieldStatus] != "ESTABLISHED" {
		t.Errorf("tunnel = %v", tun)
	}

	mustCreate(t, m, regional(ColVPNTunnels, "t0b"), tunnelBody(0))

	if state := redundancy(t, m); state != "CONNECTION_REDUNDANCY_NOT_MET" {
		t.Errorf("two tunnels on interface 0: %s", state)
	}

	mustCreate(t, m, regional(ColVPNTunnels, "t1"), tunnelBody(1))

	if state := redundancy(t, m); state != "CONNECTION_REDUNDANCY_MET" {
		t.Errorf("tunnels on both interfaces: %s", state)
	}

	for _, key := range []driver.GCPNetKey{
		regional(ColVPNGateways, "gw"), global(ColExternalGateways, "peer"), regional(ColRouters, "rt"),
	} {
		wantReason(t, "delete used "+key.Name, m.DeleteGCPNetResource(ctx, key), driver.GCPReasonResourceInUse)
	}

	_, err = m.GCPVPNGatewayStatus(ctx, regional(ColVPNGateways, "ghost"))
	wantCode(t, "status of missing gateway", err, cerrors.NotFound)

	gw := mustGet(t, m, regional(ColVPNGateways, "gw"))
	requireNoError(t, m.SetGCPNetResourceLabels(ctx, regional(ColVPNGateways, "gw"),
		map[string]string{"a": "b"}, str(gw, fieldLabelFingerprint)))
	wantReason(t, "stale label fingerprint", m.SetGCPNetResourceLabels(ctx, regional(ColVPNGateways, "gw"),
		nil, str(gw, fieldLabelFingerprint)), driver.GCPReasonConditionNotMet)
	wantCode(t, "labels on mirroring", m.SetGCPNetResourceLabels(ctx, regional(ColPacketMirrorings, "x"), nil, ""),
		cerrors.NotFound)
}

func redundancy(t *testing.T, m *Mock) string {
	t.Helper()

	raw, err := m.GCPVPNGatewayStatus(context.Background(), regional(ColVPNGateways, "gw"))
	requireNoError(t, err)

	var st struct {
		Result struct {
			VPNConnections []struct {
				HA struct {
					State string `json:"state"`
				} `json:"highAvailabilityRequirementState"`
			} `json:"vpnConnections"`
		} `json:"result"`
	}

	requireNoError(t, json.Unmarshal(raw, &st))

	if len(st.Result.VPNConnections) != 1 {
		t.Fatalf("connections = %d", len(st.Result.VPNConnections))
	}

	return st.Result.VPNConnections[0].HA.State
}

func TestInterconnectRules(t *testing.T) {
	ctx := context.Background()
	m := netFixture(t)
	ic := global(ColInterconnects, "ic")
	mustCreate(t, m, ic, `{"interconnectType":"DEDICATED","linkType":"LINK_TYPE_ETHERNET_10G_LR","requestedLinkCount":1}`)

	_, err := m.CreateGCPNetResource(ctx, global(ColInterconnects, "x"), json.RawMessage(`{"interconnectType":"DEDICATED"}`))
	wantCode(t, "no link type", err, cerrors.InvalidArgument)

	at := mustCreate(t, m, regional(ColAttachments, "at"), `{"router":"rt","interconnect":"ic","vlanTag8021q":100}`)
	if at[fieldVlan] != float64(100) || at["cloudRouterIpAddress"] == "" {
		t.Errorf("attachment = %v", at)
	}

	_, err = m.CreateGCPNetResource(ctx, regional(ColAttachments, "dup"),
		json.RawMessage(`{"router":"rt","interconnect":"ic","vlanTag8021q":100}`))
	wantCode(t, "vlan in use", err, cerrors.InvalidArgument)

	auto := mustCreate(t, m, regional(ColAttachments, "auto"), `{"router":"rt","interconnect":"ic"}`)
	if auto[fieldVlan] != float64(minVlan) {
		t.Errorf("auto vlan = %v", auto[fieldVlan])
	}

	part := mustCreate(t, m, regional(ColAttachments, "pa"), `{"router":"rt","type":"PARTNER"}`)
	if part[fieldState] != "PENDING_PARTNER" || str(part, "pairingKey") == "" {
		t.Errorf("partner = %v", part)
	}

	_, err = m.CreateGCPNetResource(ctx, regional(ColAttachments, "mtu"),
		json.RawMessage(`{"router":"rt","type":"PARTNER","mtu":123456}`))
	wantCode(t, "bad mtu", err, cerrors.InvalidArgument)

	// The interconnect as read back, with its derived attachment list, patches.
	read := mustGet(t, m, ic)
	if len(list(read, ColAttachments)) != 2 {
		t.Fatalf("attachments on read = %v", read[ColAttachments])
	}

	read[fieldDescription] = "new"
	read[fieldLinkCount] = float64(2)
	body, _ := json.Marshal(read)

	_, err = m.PatchGCPNetResource(ctx, ic, body)
	requireNoError(t, err)

	if got := mustGet(t, m, ic); got["provisionedLinkCount"] != float64(2) || got[fieldDescription] != "new" {
		t.Errorf("patched interconnect = %v", got)
	}

	for what, patch := range map[string]string{
		"link count 500":    `{"requestedLinkCount":500}`,
		"link count string": `{"requestedLinkCount":"junk"}`,
		"link type":         `{"linkType":"BOGUS"}`,
		"admin string":      `{"adminEnabled":"yes"}`,
		"immutable type":    `{"interconnectType":"PARTNER"}`,
	} {
		_, err = m.PatchGCPNetResource(ctx, ic, json.RawMessage(patch))
		wantCode(t, what, err, cerrors.InvalidArgument)
	}

	for what, patch := range map[string]string{
		"attachment mtu":          `{"mtu":123456}`,
		"router and bad bandwith": `{"router":"rt","bandwidth":"BOGUS"}`,
	} {
		_, err = m.PatchGCPNetResource(ctx, regional(ColAttachments, "at"), json.RawMessage(patch))
		wantCode(t, what, err, cerrors.InvalidArgument)
	}

	_, err = m.PatchGCPNetResource(ctx, regional(ColAttachments, "at"), json.RawMessage(`{"router":"ghost"}`))
	wantCode(t, "missing router", err, cerrors.NotFound)

	_, err = m.PatchGCPNetResource(ctx, regional(ColAttachments, "at"), json.RawMessage(`{"mtu":1500}`))
	requireNoError(t, err)

	wantReason(t, "delete used interconnect", m.DeleteGCPNetResource(ctx, ic), driver.GCPReasonResourceInUse)
}

func TestPacketMirroringRules(t *testing.T) {
	ctx := context.Background()
	m := netFixture(t)
	pm := regional(ColPacketMirrorings, "pm")
	base := `"network":{"url":"global/networks/n1"},"collectorIlb":{"url":"c"},`

	mustCreate(t, m, pm, `{`+base+`"mirroredResources":{"subnetworks":[{"url":"s1"}],"instances":[{"url":"i1"}]}}`)

	for what, body := range map[string]string{
		"string priority": `{` + base + `"priority":"abc","mirroredResources":{"tags":["a"]}}`,
		"priority range":  `{` + base + `"priority":70000,"mirroredResources":{"tags":["a"]}}`,
		"enable":          `{` + base + `"enable":"MAYBE","mirroredResources":{"tags":["a"]}}`,
		"filter":          `{` + base + `"filter":{"cidrRanges":["x"]},"mirroredResources":{"tags":["a"]}}`,
		"no collector":    `{"network":{"url":"global/networks/n1"},"mirroredResources":{"tags":["a"]}}`,
	} {
		_, err := m.CreateGCPNetResource(ctx, regional(ColPacketMirrorings, "x"), json.RawMessage(body))
		wantCode(t, what, err, cerrors.InvalidArgument)
	}

	_, err := m.CreateGCPNetResource(ctx, regional(ColPacketMirrorings, "y"),
		json.RawMessage(`{`+base+`"mirroredResources":{"subnetworks":[{"url":"ghost"}]}}`))
	wantCode(t, "missing subnet", err, cerrors.NotFound)

	_, err = m.PatchGCPNetResource(ctx, pm, json.RawMessage(`{"priority":"abc"}`))
	wantCode(t, "patch string priority", err, cerrors.InvalidArgument)

	_, err = m.PatchGCPNetResource(ctx, pm, json.RawMessage(`{"priority":5}`))
	requireNoError(t, err)

	if user := m.GCPNetworkUser(ctx, tNetwork); user == "" {
		t.Error("mirrored network has no user")
	}
}

func TestPublicPrefixRules(t *testing.T) {
	ctx := context.Background()
	m := netFixture(t)
	pap := global(ColAdvertised, "pap")
	mustCreate(t, m, pap, `{"ipCidrRange":"203.0.113.0/24"}`)

	for what, body := range map[string]string{
		"overlap":   `{"ipCidrRange":"203.0.113.128/25"}`,
		"not range": `{"ipCidrRange":"203.0.113.1/24"}`,
		"no range":  `{}`,
		"pdp scope": `{"ipCidrRange":"198.51.100.0/24","pdpScope":"X"}`,
	} {
		_, err := m.CreateGCPNetResource(ctx, global(ColAdvertised, "x"), json.RawMessage(body))
		wantCode(t, what, err, cerrors.InvalidArgument)
	}

	pdp := regional(ColDelegated, "pdp")
	mustCreate(t, m, pdp, `{"ipCidrRange":"203.0.113.0/28","parentPrefix":"pap",`+
		`"publicDelegatedSubPrefixs":[{"ipCidrRange":"203.0.113.0/29"}]}`)

	for what, body := range map[string]string{
		"overlapping child": `{"ipCidrRange":"203.0.113.8/29","parentPrefix":"pap"}`,
		"sub prefix out":    `{"ipCidrRange":"203.0.113.64/28","parentPrefix":"pap","publicDelegatedSubPrefixs":[{"ipCidrRange":"10.0.0.0/29"}]}`,
		"no parent":         `{"ipCidrRange":"203.0.113.64/28"}`,
	} {
		_, err := m.CreateGCPNetResource(ctx, regional(ColDelegated, "x"), json.RawMessage(body))
		if err == nil {
			t.Errorf("%s: accepted", what)
		}
	}

	// The advertised prefix as read back, with its derived children, patches.
	read := mustGet(t, m, pap)
	if len(list(read, fieldDelegatedChildren)) != 1 {
		t.Fatalf("children = %v", read[fieldDelegatedChildren])
	}

	read[fieldDescription] = "x"
	read[fieldStatus] = "ANNOUNCED_TO_INTERNET"
	body, _ := json.Marshal(read)

	_, err := m.PatchGCPNetResource(ctx, pap, body)
	requireNoError(t, err)

	_, err = m.PatchGCPNetResource(ctx, pap, json.RawMessage(`{"fingerprint":"stale"}`))
	wantReason(t, "stale fingerprint", err, driver.GCPReasonConditionNotMet)

	_, err = m.PatchGCPNetResource(ctx, pdp, json.RawMessage(`{"publicDelegatedSubPrefixs":[{"ipCidrRange":"1.2.3.0/29"}]}`))
	wantCode(t, "sub prefix outside", err, cerrors.InvalidArgument)

	wantReason(t, "delete parent", m.DeleteGCPNetResource(ctx, pap), driver.GCPReasonResourceInUse)

	all, err := m.ListGCPNetResources(ctx, ColDelegated, "", "")
	requireNoError(t, err)

	if len(all) != 1 {
		t.Errorf("delegated = %d", len(all))
	}

	_, err = m.CreateGCPNetResource(ctx, global("bogus", "x"), json.RawMessage(`{}`))
	wantCode(t, "unknown collection", err, cerrors.Unimplemented)

	_, err = m.CreateGCPNetResource(ctx, global(ColAdvertised, "Bad_Name"), json.RawMessage(`{"ipCidrRange":"192.0.2.0/24"}`))
	wantCode(t, "bad name", err, cerrors.InvalidArgument)

	_, err = m.CreateGCPNetResource(ctx, pap, json.RawMessage(`{"ipCidrRange":"192.0.2.0/24"}`))
	wantCode(t, "exists", err, cerrors.AlreadyExists)
}

func TestAttachmentMTUAsString(t *testing.T) {
	m := netFixture(t)

	got := mustCreate(t, m, regional(ColAttachments, "pa"), `{"router":"rt","type":"PARTNER","mtu":"1500"}`)
	if got[fieldMTU] != float64(1500) {
		t.Errorf("mtu = %#v, want 1500", got[fieldMTU])
	}
}
