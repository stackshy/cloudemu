package clouddns

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func TestPolicyLifecycleAndValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreatePolicy(ctx, "p", &driver.GCPPolicy{Name: "Bad_Name"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad name: want InvalidArgument, got %v", err)
	}

	bad := driver.GCPPolicy{Name: "pol", AlternativeNameServers: &driver.AlternativeNameServerConfig{
		TargetNameServers: []driver.ForwardingTarget{{IPv4Address: "nope"}},
	}}
	if _, err := m.CreatePolicy(ctx, "p", &bad); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad target: want InvalidArgument, got %v", err)
	}

	created, err := m.CreatePolicy(ctx, "p", &driver.GCPPolicy{Name: "pol", EnableLogging: true, Networks: []string{"n1"}})
	if err != nil || created.ID == "" {
		t.Fatalf("create: %v %+v", err, created)
	}

	if _, err = m.CreatePolicy(ctx, "p", &driver.GCPPolicy{Name: "pol"}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate: want AlreadyExists, got %v", err)
	}

	if _, err = m.CreatePolicy(ctx, "other", &driver.GCPPolicy{Name: "pol"}); err != nil {
		t.Fatalf("same name in other project: %v", err)
	}

	if err = m.DeletePolicy(ctx, "p", "pol"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("delete attached: want InvalidArgument, got %v", err)
	}

	upd, err := m.UpdatePolicy(ctx, "p", &driver.GCPPolicy{Name: "pol", Description: "d"})
	if err != nil || upd.ID != created.ID || upd.Description != "d" || len(upd.Networks) != 0 {
		t.Fatalf("update: %v %+v", err, upd)
	}

	list, _ := m.ListPolicies(ctx, "p")
	if len(list) != 1 {
		t.Fatalf("list scoped to project: got %d", len(list))
	}

	if err = m.DeletePolicy(ctx, "p", "pol"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err = m.GetPolicy(ctx, "p", "pol"); !cerrors.IsNotFound(err) {
		t.Fatalf("get deleted: want NotFound, got %v", err)
	}
}

func TestResponsePolicyAndRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateResponsePolicyRule(ctx, "p", "missing", &driver.GCPResponsePolicyRule{}); !cerrors.IsNotFound(err) {
		t.Fatalf("rule on missing policy: want NotFound, got %v", err)
	}

	if _, err := m.CreateResponsePolicy(ctx, "p", &driver.GCPResponsePolicy{Name: "rp"}); err != nil {
		t.Fatal(err)
	}

	local := []driver.RuleRecordSet{{Name: "x.example.com.", Type: "A", TTL: 30, Rrdatas: []string{"1.1.1.1"}}}
	invalid := []driver.GCPResponsePolicyRule{
		{RuleName: "r", DNSName: "x.example.com."},
		{RuleName: "r", DNSName: "x.example.com", Behavior: "bypassResponsePolicy"},
		{RuleName: "r", DNSName: "x.example.com.", Behavior: "bypassResponsePolicy", LocalData: local},
		{RuleName: "r", DNSName: "x.example.com.", Behavior: "nope"},
		{RuleName: "r", DNSName: "y.example.com.", LocalData: local},
		{RuleName: "r", DNSName: "x.example.com.", LocalData: []driver.RuleRecordSet{{Name: "x.example.com.", Type: "NS", Rrdatas: []string{"a."}}}},
		{RuleName: "r", DNSName: "x.example.com.", LocalData: []driver.RuleRecordSet{{Name: "x.example.com.", Type: "A", Rrdatas: []string{"zzz"}}}},
	}

	for i := range invalid {
		if _, err := m.CreateResponsePolicyRule(ctx, "p", "rp", &invalid[i]); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("invalid[%d]: want InvalidArgument, got %v", i, err)
		}
	}

	rule := driver.GCPResponsePolicyRule{RuleName: "r1", DNSName: "x.example.com.", LocalData: local}
	if _, err := m.CreateResponsePolicyRule(ctx, "p", "rp", &rule); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateResponsePolicyRule(ctx, "p", "rp", &rule); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate rule: %v", err)
	}

	if err := m.DeleteResponsePolicy(ctx, "p", "rp"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("delete with rules: want InvalidArgument, got %v", err)
	}

	if err := m.DeleteResponsePolicyRule(ctx, "p", "rp", "r1"); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteResponsePolicyRule(ctx, "p", "rp", "r1"); !cerrors.IsNotFound(err) {
		t.Fatalf("delete missing rule: %v", err)
	}

	if _, err := m.UpdateResponsePolicy(ctx, "p", &driver.GCPResponsePolicy{Name: "rp", Networks: []string{"n"}}); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteResponsePolicy(ctx, "p", "rp"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("delete attached: want InvalidArgument, got %v", err)
	}
}

func TestZoneOperationsAndDNSKeys(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	signed, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "signed", DNSSECConfig: &driver.DNSSECConfig{
		State: "on", DefaultKeySpecs: []driver.DNSKeySpec{{KeyType: "keySigning", Algorithm: "ecdsap256sha256", KeyLength: 256}},
	}})
	if err != nil {
		t.Fatal(err)
	}

	plain, _ := m.CreateZone(ctx, driver.ZoneConfig{Name: "plain"})

	keys, err := m.ListDNSKeys(ctx, signed.ID, []string{"sha1", "sha384"})
	if err != nil || len(keys) != 2 {
		t.Fatalf("keys: %v %d", err, len(keys))
	}

	if keys[0].Type != "keySigning" || keys[0].Algorithm != "ecdsap256sha256" || keys[0].KeyLength != 256 || len(keys[0].Digests) != 2 {
		t.Fatalf("ksk: %+v", keys[0])
	}

	if keys[1].Type != "zoneSigning" || keys[1].KeyLength != defaultZSKLength || len(keys[1].Digests) != 0 {
		t.Fatalf("zsk: %+v", keys[1])
	}

	again, _ := m.ListDNSKeys(ctx, signed.ID, []string{"sha1", "sha384"})
	if again[0].PublicKey != keys[0].PublicKey || again[0].KeyTag != keys[0].KeyTag {
		t.Fatal("keys must be stable across calls")
	}

	if none, _ := m.ListDNSKeys(ctx, plain.ID, nil); len(none) != 0 {
		t.Fatalf("unsigned zone must have no keys, got %d", len(none))
	}

	if _, err = m.ListDNSKeys(ctx, "nope", nil); !cerrors.IsNotFound(err) {
		t.Fatalf("missing zone: %v", err)
	}

	op1, err := m.RecordZoneOperation(ctx, plain.ID, &driver.ZoneOperation{Type: "insert", NewZone: plain})
	if err != nil || op1.ID != "1" {
		t.Fatalf("op1: %v %+v", err, op1)
	}

	op2, _ := m.RecordZoneOperation(ctx, plain.ID, &driver.ZoneOperation{Type: "update", OldZone: plain, NewZone: plain})
	if op2.ID != "2" {
		t.Fatalf("op2 id %s", op2.ID)
	}

	ops, _ := m.ListZoneOperations(ctx, plain.ID)
	if len(ops) != 2 || ops[0].Type != "insert" {
		t.Fatalf("ops: %+v", ops)
	}

	if _, err = m.GetZoneOperation(ctx, plain.ID, "9"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing op: %v", err)
	}

	if err = m.DeleteZone(ctx, plain.ID); err != nil {
		t.Fatal(err)
	}

	if _, err = m.ListZoneOperations(ctx, plain.ID); !cerrors.IsNotFound(err) {
		t.Fatalf("ops of deleted zone: %v", err)
	}
}

func TestExtrasSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreatePolicy(ctx, "p", &driver.GCPPolicy{Name: "pol", Networks: []string{"n"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateResponsePolicy(ctx, "p", &driver.GCPResponsePolicy{Name: "rp"}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateResponsePolicyRule(ctx, "p", "rp", &driver.GCPResponsePolicyRule{
		RuleName: "r", DNSName: "x.", Behavior: "bypassResponsePolicy",
	}); err != nil {
		t.Fatal(err)
	}

	z, _ := m.CreateZone(ctx, driver.ZoneConfig{Name: "z"})
	if _, err := m.RecordZoneOperation(ctx, z.ID, &driver.ZoneOperation{Type: "insert"}); err != nil {
		t.Fatal(err)
	}

	m2 := restored(t, m)

	var err error
	if _, err = m2.GetPolicy(ctx, "p", "pol"); err != nil {
		t.Fatalf("policy lost: %v", err)
	}

	if _, err = m2.GetResponsePolicyRule(ctx, "p", "rp", "r"); err != nil {
		t.Fatalf("rule lost: %v", err)
	}

	if ops, _ := m2.ListZoneOperations(ctx, z.ID); len(ops) != 1 {
		t.Fatalf("ops lost: %d", len(ops))
	}
}

// managedZones.update replaces the DNSSEC block, so what it leaves out gets the
// default. A patch keeps it.
func TestReplaceDNSSECFillsDefaults(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	z, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z", DNSSECConfig: &driver.DNSSECConfig{State: "off", NonExistence: "nsec"}})
	require.NoError(t, err)

	partial := &driver.DNSSECConfig{State: "off"}

	patched, err := m.UpdateZone(ctx, driver.ZoneConfig{Name: z.Name, DNSSECConfig: partial})
	require.NoError(t, err)
	require.Equal(t, "nsec", patched.DNSSECConfig.NonExistence)

	replaced, err := m.UpdateZone(ctx, driver.ZoneConfig{Name: z.Name, DNSSECConfig: partial, ReplaceDNSSEC: true})
	require.NoError(t, err)
	require.Equal(t, driver.GCPDNSSECNonExistence3, replaced.DNSSECConfig.NonExistence)

	replaced, err = m.UpdateZone(ctx, driver.ZoneConfig{Name: z.Name, DNSSECConfig: &driver.DNSSECConfig{}, ReplaceDNSSEC: true})
	require.NoError(t, err)
	require.Equal(t, driver.GCPDNSSECOff, replaced.DNSSECConfig.State)
}
