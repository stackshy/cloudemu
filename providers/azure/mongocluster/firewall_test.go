package mongocluster_test

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure/mongocluster"
)

func TestFirewallRuleLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	rule := &mongocluster.FirewallRule{Name: "office", StartIPAddress: "10.0.0.1", EndIPAddress: "10.0.0.9"}

	if _, _, err := m.CreateOrUpdateFirewallRule(ctx, "s", "rg", "mc", rule); !cerrors.IsNotFound(err) {
		t.Fatalf("rule on missing cluster: got %v, want NotFound", err)
	}

	if _, _, err := m.CreateOrUpdateCluster(ctx, "s", "rg", "mc", "eastus", standardInput()); err != nil {
		t.Fatal(err)
	}

	got, created, err := m.CreateOrUpdateFirewallRule(ctx, "s", "rg", "mc", rule)
	if err != nil || !created || got.ProvisioningState != "Succeeded" {
		t.Fatalf("create: %+v created=%v err=%v", got, created, err)
	}

	rule.EndIPAddress = "10.0.0.20"

	if got, created, err = m.CreateOrUpdateFirewallRule(ctx, "s", "rg", "MC", rule); err != nil || created ||
		got.EndIPAddress != "10.0.0.20" {
		t.Fatalf("update: %+v created=%v err=%v", got, created, err)
	}

	rules, err := m.ListFirewallRules(ctx, "s", "rg", "mc")
	if err != nil || len(rules) != 1 {
		t.Fatalf("list: %v %v", rules, err)
	}

	if _, err := m.GetFirewallRule(ctx, "s", "rg", "mc", "missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("get missing: %v", err)
	}

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := newMock()
	if err := restored.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}

	if r, err := restored.GetFirewallRule(ctx, "s", "rg", "mc", "office"); err != nil || r.StartIPAddress != "10.0.0.1" {
		t.Fatalf("after restore: %+v %v", r, err)
	}

	if _, err := m.DeleteCluster(ctx, "s", "rg", "mc"); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.CreateOrUpdateCluster(ctx, "s", "rg", "mc", "eastus", standardInput()); err != nil {
		t.Fatal(err)
	}

	if rules, _ := m.ListFirewallRules(ctx, "s", "rg", "mc"); len(rules) != 0 {
		t.Fatalf("recreated cluster inherited rules: %v", rules)
	}
}

func TestFirewallRuleValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdateCluster(ctx, "s", "rg", "mc", "eastus", standardInput()); err != nil {
		t.Fatal(err)
	}

	tests := []mongocluster.FirewallRule{
		{Name: "", StartIPAddress: "1.1.1.1", EndIPAddress: "1.1.1.1"},
		{Name: "r", StartIPAddress: "nope", EndIPAddress: "1.1.1.1"},
		{Name: "r", StartIPAddress: "1.1.1.1", EndIPAddress: "::1"},
		{Name: "r", StartIPAddress: "1.1.1.9", EndIPAddress: "1.1.1.1"},
	}

	for i := range tests {
		if _, _, err := m.CreateOrUpdateFirewallRule(ctx, "s", "rg", "mc", &tests[i]); !cerrors.IsInvalidArgument(err) {
			t.Errorf("case %d: got %v, want InvalidArgument", i, err)
		}
	}
}
