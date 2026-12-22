package clouddns_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
)

func requireStatus(t *testing.T, err error, want int) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != want {
		t.Fatalf("want HTTP %d, got %v", want, err)
	}
}

func TestSDKPolicies(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	created, err := svc.Policies.Create(testProject, &dns.Policy{
		Name: "pol", Description: "d", EnableInboundForwarding: true, EnableLogging: true,
		Networks: []*dns.PolicyNetwork{{NetworkUrl: netA}},
		AlternativeNameServerConfig: &dns.PolicyAlternativeNameServerConfig{
			TargetNameServers: []*dns.PolicyAlternativeNameServerConfigTargetNameServer{{Ipv4Address: "10.0.0.5", ForwardingPath: "private"}},
		},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if created.Id == 0 || created.Kind != "dns#policy" || !created.EnableInboundForwarding || len(created.Networks) != 1 ||
		created.AlternativeNameServerConfig.TargetNameServers[0].ForwardingPath != "private" {
		t.Fatalf("created: %+v", created)
	}

	_, err = svc.Policies.Create(testProject, &dns.Policy{Name: "pol"}).Context(ctx).Do()
	requireStatus(t, err, http.StatusConflict)

	_, err = svc.Policies.Create(testProject, &dns.Policy{Name: "BAD"}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest)

	_, err = svc.Policies.Create(testProject, &dns.Policy{
		Name: "badtarget", AlternativeNameServerConfig: &dns.PolicyAlternativeNameServerConfig{
			TargetNameServers: []*dns.PolicyAlternativeNameServerConfigTargetNameServer{{Ipv4Address: "x"}},
		},
	}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest)

	err = svc.Policies.Delete(testProject, "pol").Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest)

	patched, err := svc.Policies.Patch(testProject, "pol", &dns.Policy{
		Description: "d2", EnableLogging: false, ForceSendFields: []string{"EnableLogging", "Networks"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if patched.Policy.Description != "d2" || patched.Policy.EnableLogging || !patched.Policy.EnableInboundForwarding ||
		len(patched.Policy.Networks) != 0 || patched.Policy.AlternativeNameServerConfig == nil {
		t.Fatalf("patch merge wrong: %+v", patched.Policy)
	}

	upd, err := svc.Policies.Update(testProject, "pol", &dns.Policy{Name: "pol"}).Context(ctx).Do()
	if err != nil || upd.Policy.Description != "" || upd.Policy.AlternativeNameServerConfig != nil {
		t.Fatalf("update must replace: %v %+v", err, upd)
	}

	list, err := svc.Policies.List(testProject).Context(ctx).Do()
	if err != nil || len(list.Policies) != 1 {
		t.Fatalf("list: %v %+v", err, list)
	}

	if err = svc.Policies.Delete(testProject, "pol").Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = svc.Policies.Get(testProject, "pol").Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound)
}

func TestSDKResponsePoliciesAndRules(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	rp, err := svc.ResponsePolicies.Create(testProject, &dns.ResponsePolicy{
		ResponsePolicyName: "rp", Description: "d", Networks: []*dns.ResponsePolicyNetwork{{NetworkUrl: netA}},
	}).Context(ctx).Do()
	if err != nil || rp.Id == 0 || len(rp.Networks) != 1 {
		t.Fatalf("create: %v %+v", err, rp)
	}

	_, err = svc.ResponsePolicies.Create(testProject, &dns.ResponsePolicy{ResponsePolicyName: "rp"}).Context(ctx).Do()
	requireStatus(t, err, http.StatusConflict)

	local := &dns.ResponsePolicyRuleLocalData{LocalDatas: []*dns.ResourceRecordSet{
		{Name: "x.example.com.", Type: "A", Ttl: 30, Rrdatas: []string{"1.1.1.1"}},
	}}

	rule, err := svc.ResponsePolicyRules.Create(testProject, "rp", &dns.ResponsePolicyRule{
		RuleName: "r1", DnsName: "x.example.com.", LocalData: local,
	}).Context(ctx).Do()
	if err != nil || rule.LocalData.LocalDatas[0].Rrdatas[0] != "1.1.1.1" {
		t.Fatalf("rule create: %v %+v", err, rule)
	}

	_, err = svc.ResponsePolicyRules.Create(testProject, "rp", &dns.ResponsePolicyRule{RuleName: "r1", DnsName: "x.example.com.", LocalData: local}).Context(ctx).Do()
	requireStatus(t, err, http.StatusConflict)

	_, err = svc.ResponsePolicyRules.Create(testProject, "rp", &dns.ResponsePolicyRule{RuleName: "r2", DnsName: "y.example.com.", LocalData: local}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest)

	_, err = svc.ResponsePolicyRules.Create(testProject, "nope", &dns.ResponsePolicyRule{RuleName: "r", DnsName: "x.", Behavior: "bypassResponsePolicy"}).Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound)

	patched, err := svc.ResponsePolicyRules.Patch(testProject, "rp", "r1", &dns.ResponsePolicyRule{Behavior: "bypassResponsePolicy"}).Context(ctx).Do()
	if err != nil || patched.ResponsePolicyRule.Behavior != "bypassResponsePolicy" || patched.ResponsePolicyRule.LocalData != nil {
		t.Fatalf("rule patch: %v %+v", err, patched)
	}

	rules, err := svc.ResponsePolicyRules.List(testProject, "rp").Context(ctx).Do()
	if err != nil || len(rules.ResponsePolicyRules) != 1 {
		t.Fatalf("rules list: %v", err)
	}

	requireStatus(t, svc.ResponsePolicies.Delete(testProject, "rp").Context(ctx).Do(), http.StatusBadRequest)

	if err = svc.ResponsePolicyRules.Delete(testProject, "rp", "r1").Context(ctx).Do(); err != nil {
		t.Fatalf("rule delete: %v", err)
	}

	pp, err := svc.ResponsePolicies.Patch(testProject, "rp", &dns.ResponsePolicy{
		Description: "d2", ForceSendFields: []string{"Networks"},
	}).Context(ctx).Do()
	if err != nil || pp.ResponsePolicy.Description != "d2" || len(pp.ResponsePolicy.Networks) != 0 {
		t.Fatalf("patch: %v %+v", err, pp)
	}

	if err = svc.ResponsePolicies.Delete(testProject, "rp").Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = svc.ResponsePolicies.Get(testProject, "rp").Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound)
}

func TestSDKZoneOperationsDNSKeysProject(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	_, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name: "signed", DnsName: "signed.example.com.", DnssecConfig: &dns.ManagedZoneDnsSecConfig{State: "on"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	_, err = svc.ManagedZones.Create(testProject, &dns.ManagedZone{Name: "plain", DnsName: "plain.example.com."}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	op, err := svc.ManagedZones.Patch(testProject, "signed", &dns.ManagedZone{Description: "after"}).Context(ctx).Do()
	if err != nil || op.ZoneContext == nil || op.ZoneContext.OldValue.Description != "" || op.ZoneContext.NewValue.Description != "after" {
		t.Fatalf("patch op zoneContext: %v %+v", err, op)
	}

	ops, err := svc.ManagedZoneOperations.List(testProject, "signed").Context(ctx).Do()
	if err != nil || len(ops.Operations) != 2 || ops.Operations[0].Type != "insert" || ops.Operations[0].ZoneContext.OldValue != nil {
		t.Fatalf("ops list: %v %+v", err, ops)
	}

	got, err := svc.ManagedZoneOperations.Get(testProject, "signed", op.Id).Context(ctx).Do()
	if err != nil || got.Type != "update" {
		t.Fatalf("op get: %v %+v", err, got)
	}

	_, err = svc.ManagedZoneOperations.Get(testProject, "signed", "999").Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound)

	keys, err := svc.DnsKeys.List(testProject, "signed").DigestType("sha256").Context(ctx).Do()
	if err != nil || len(keys.DnsKeys) != 2 || keys.DnsKeys[0].Type != "keySigning" || len(keys.DnsKeys[0].Digests) != 1 ||
		keys.DnsKeys[0].Digests[0].Type != "sha256" || keys.DnsKeys[0].PublicKey == "" {
		t.Fatalf("keys: %v %+v", err, keys)
	}

	one, err := svc.DnsKeys.Get(testProject, "signed", "1").Context(ctx).Do()
	if err != nil || one.Type != "zoneSigning" {
		t.Fatalf("key get: %v", err)
	}

	_, err = svc.DnsKeys.Get(testProject, "signed", "7").Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound)

	none, err := svc.DnsKeys.List(testProject, "plain").Context(ctx).Do()
	if err != nil || len(none.DnsKeys) != 0 {
		t.Fatalf("unsigned keys: %v %+v", err, none)
	}

	proj, err := svc.Projects.Get(testProject).Context(ctx).Do()
	if err != nil || proj.Id != testProject || proj.Number == 0 || proj.Quota.ManagedZones == 0 {
		t.Fatalf("project: %v %+v", err, proj)
	}
}

func TestSDKRRSetResourceAPI(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	if _, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{Name: "z", DnsName: "example.com."}).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	rr, err := svc.ResourceRecordSets.Create(testProject, "z", &dns.ResourceRecordSet{
		Name: "a.example.com.", Type: "A", Ttl: 60, Rrdatas: []string{"1.2.3.4"},
	}).Context(ctx).Do()
	if err != nil || rr.Kind != "dns#resourceRecordSet" {
		t.Fatalf("create: %v %+v", err, rr)
	}

	_, err = svc.ResourceRecordSets.Create(testProject, "z", &dns.ResourceRecordSet{
		Name: "a.example.com.", Type: "A", Ttl: 60, Rrdatas: []string{"1.2.3.4"},
	}).Context(ctx).Do()
	requireStatus(t, err, http.StatusConflict)

	_, err = svc.ResourceRecordSets.Create(testProject, "z", &dns.ResourceRecordSet{
		Name: "a.other.org.", Type: "A", Ttl: 60, Rrdatas: []string{"1.2.3.4"},
	}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest)

	got, err := svc.ResourceRecordSets.Get(testProject, "z", "a.example.com.", "A").Context(ctx).Do()
	if err != nil || got.Ttl != 60 {
		t.Fatalf("get: %v %+v", err, got)
	}

	patched, err := svc.ResourceRecordSets.Patch(testProject, "z", "a.example.com.", "A", &dns.ResourceRecordSet{
		Ttl: 120, Rrdatas: []string{"5.6.7.8"},
	}).Context(ctx).Do()
	if err != nil || patched.Ttl != 120 || patched.Rrdatas[0] != "5.6.7.8" {
		t.Fatalf("patch: %v %+v", err, patched)
	}

	ttlOnly, err := svc.ResourceRecordSets.Patch(testProject, "z", "a.example.com.", "A", &dns.ResourceRecordSet{Ttl: 30}).Context(ctx).Do()
	if err != nil || ttlOnly.Ttl != 30 || ttlOnly.Rrdatas[0] != "5.6.7.8" {
		t.Fatalf("ttl-only patch must keep rrdatas: %v %+v", err, ttlOnly)
	}

	// A patch that changes nothing records no change.
	if _, err = svc.ResourceRecordSets.Patch(testProject, "z", "a.example.com.", "A", &dns.ResourceRecordSet{Ttl: 30}).
		Context(ctx).Do(); err != nil {
		t.Fatalf("no-op patch: %v", err)
	}

	if _, err = svc.ResourceRecordSets.Delete(testProject, "z", "a.example.com.", "A").Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = svc.ResourceRecordSets.Get(testProject, "z", "a.example.com.", "A").Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound)

	_, err = svc.ResourceRecordSets.Delete(testProject, "z", "a.example.com.", "A").Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound)

	_, err = svc.ResourceRecordSets.Delete(testProject, "z", "example.com.", "SOA").Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest)

	changes, err := svc.Changes.List(testProject, "z").Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	// seed apex + create + patch + patch + delete
	const wantChanges = 5
	if len(changes.Changes) != wantChanges {
		t.Fatalf("per-record mutations must appear as changes, got %d", len(changes.Changes))
	}

	for _, c := range changes.Changes {
		for _, rs := range append(append([]*dns.ResourceRecordSet{}, c.Additions...), c.Deletions...) {
			if rs.Kind != "dns#resourceRecordSet" {
				t.Fatalf("change entry kind = %q", rs.Kind)
			}
		}
	}
}

func TestSDKChangeAdditionsCarryKind(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	if _, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{Name: "z", DnsName: "example.com."}).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	ch, err := svc.Changes.Create(testProject, "z", &dns.Change{Additions: []*dns.ResourceRecordSet{
		{Name: "b.example.com.", Type: "A", Ttl: 60, Rrdatas: []string{"1.2.3.4"}},
	}}).Context(ctx).Do()
	if err != nil || ch.Additions[0].Kind != "dns#resourceRecordSet" {
		t.Fatalf("addition kind: %v %+v", err, ch)
	}
}
