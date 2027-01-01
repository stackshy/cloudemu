package firewall

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
)

func TestRuleCollectionGroupsSurviveSnapshotAndGoWithPolicy(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, _, err := src.CreateOrUpdateRuleCollectionGroup(ctx, "rg", "fp", "g", driver.RuleCollectionGroup{Priority: 500}); err == nil {
		t.Fatal("group created under a missing policy")
	}

	if _, _, err := src.CreateOrUpdateFirewallPolicy(ctx, "rg", "fp", driver.FirewallPolicy{}); err != nil {
		t.Fatal(err)
	}

	g := driver.RuleCollectionGroup{Priority: 500, RuleCollections: []any{
		map[string]any{"name": "c1", "priority": float64(200), "ruleCollectionType": "FirewallPolicyFilterRuleCollection"},
	}}
	if _, _, err := src.CreateOrUpdateRuleCollectionGroup(ctx, "rg", "fp", "g", g); err != nil {
		t.Fatal(err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got, err := dst.GetRuleCollectionGroup(ctx, "RG", "FP", "G")
	if err != nil || got.Priority != 500 || len(got.RuleCollections) != 1 {
		t.Fatalf("group after restore = %v, %v", got, err)
	}

	if err := dst.DeleteFirewallPolicy(ctx, "rg", "fp"); err != nil {
		t.Fatal(err)
	}

	if _, err := dst.GetRuleCollectionGroup(ctx, "rg", "fp", "g"); err == nil {
		t.Error("group outlived its policy")
	}
}

func TestRuleCollectionTypes(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, _, err := m.CreateOrUpdateFirewallPolicy(ctx, "rg", "fp", driver.FirewallPolicy{}); err != nil {
		t.Fatal(err)
	}

	coll := func(collType, action string, ruleTypes ...string) driver.RuleCollectionGroup {
		rules := make([]any, 0, len(ruleTypes))
		for _, rt := range ruleTypes {
			rules = append(rules, map[string]any{"name": "r", "ruleType": rt})
		}

		return driver.RuleCollectionGroup{Priority: 500, RuleCollections: []any{map[string]any{
			"name": "c", "priority": float64(200), "ruleCollectionType": collType,
			"action": map[string]any{"type": action}, "rules": rules,
		}}}
	}

	cases := []struct {
		name string
		g    driver.RuleCollectionGroup
		ok   bool
	}{
		{"filter with network and application rules", coll("FirewallPolicyFilterRuleCollection", "Allow", "NetworkRule", "ApplicationRule"), true},
		{"nat with nat rule", coll("FirewallPolicyNatRuleCollection", "DNAT", "NatRule"), true},
		{"filter with nat rule", coll("FirewallPolicyFilterRuleCollection", "Allow", "NatRule"), false},
		{"nat with network rule", coll("FirewallPolicyNatRuleCollection", "DNAT", "NetworkRule"), false},
		{"nat with allow action", coll("FirewallPolicyNatRuleCollection", "Allow", "NatRule"), false},
		{"unknown collection type", coll("Other", "Allow"), false},
	}

	for _, tc := range cases {
		_, _, err := m.CreateOrUpdateRuleCollectionGroup(ctx, "rg", "fp", "g", tc.g)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}
