package synapse

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func addressRange(start, end string) driver.FirewallRuleRange {
	return driver.FirewallRuleRange{StartIPAddress: start, EndIPAddress: end}
}

func putRule(t *testing.T, m *Mock, ws driver.WorkspaceRef, name string, in driver.FirewallRuleRange) bool {
	t.Helper()

	rule, created, err := m.CreateOrUpdateFirewallRule(context.Background(), ws, name, in)
	requireNoError(t, err)
	assertEqual(t, "range of the reply", rule.Range, in)

	return created
}

func assertRules(t *testing.T, m *Mock, what string, ws driver.WorkspaceRef, want map[string]driver.FirewallRuleRange) {
	t.Helper()

	list, err := m.ListFirewallRules(context.Background(), ws)
	requireNoError(t, err)

	got := map[string]driver.FirewallRuleRange{}
	for _, rule := range list {
		got[rule.Name] = rule.Range
	}

	assertEqual(t, what, got, want)
}

func TestFirewallRuleValidation(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)

	for name, in := range map[string]driver.FirewallRuleRange{
		"no addresses": {},
		"no end":       addressRange("10.0.0.1", ""),
		"not a number": addressRange("10.0.0.x", "10.0.0.1"),
		"IPv6":         addressRange("::1", "::2"),
		"mapped IPv6":  addressRange("::ffff:10.0.0.1", "10.0.0.2"),
		"a prefix":     addressRange("10.0.0.0/8", "10.0.0.1"),
		"reversed":     addressRange("10.0.1.0", "10.0.0.255"),
	} {
		if _, _, err := m.CreateOrUpdateFirewallRule(ctx, wsRef(), "r", in); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: error %v, want InvalidArgument", name, err)
		}

		err := m.ReplaceAllFirewallRules(ctx, wsRef(), map[string]driver.FirewallRuleRange{"r": in})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("replace all with %s: error %v, want InvalidArgument", name, err)
		}
	}

	assertRules(t, m, "rules after refusals", wsRef(), map[string]driver.FirewallRuleRange{})

	one := addressRange("9.255.255.255", "10.0.0.0")
	assertEqual(t, "created", putRule(t, m, wsRef(), "r", one), true)
	assertEqual(t, "created again", putRule(t, m, wsRef(), "R", addressRange("0.0.0.0", "0.0.0.0")), false)
	assertRules(t, m, "replaced rule", wsRef(), map[string]driver.FirewallRuleRange{"r": addressRange("0.0.0.0", "0.0.0.0")})
}

func TestFirewallRulesScopedToWorkspace(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)
	other := driver.WorkspaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "other"}

	_, _, err := m.CreateOrUpdateFirewallRule(ctx, other, "r", addressRange("10.0.0.1", "10.0.0.1"))
	assertNotFound(t, "create under a missing workspace", err, driver.ReasonParentNotFound, "workspace not found: other")

	_, err = m.ListFirewallRules(ctx, other)
	assertNotFound(t, "list under a missing workspace", err, driver.ReasonParentNotFound, "workspace not found: other")

	_, _, err = m.CreateOrUpdateWorkspace(ctx, other, &driver.WorkspaceInput{Location: "eastus"})
	requireNoError(t, err)

	mine, theirs := addressRange("10.0.0.1", "10.0.0.1"), addressRange("10.0.0.2", "10.0.0.2")
	putRule(t, m, wsRef(), "r", mine)
	putRule(t, m, other, "r", theirs)

	rule, err := m.GetFirewallRule(ctx, wsRef(), "R")
	requireNoError(t, err)
	assertEqual(t, "rule", *rule, driver.FirewallRule{
		ID: wsID + "/firewallRules/r", Name: "r", ProvisioningState: "Succeeded", Range: mine,
	})

	for _, want := range []bool{true, false} {
		existed, err := m.DeleteFirewallRule(ctx, wsRef(), "R")
		requireNoError(t, err)
		assertEqual(t, "existed", existed, want)
	}

	_, err = m.GetFirewallRule(ctx, wsRef(), "r")
	assertNotFound(t, "get after delete", err, "", "firewall rule not found: r")
	assertRules(t, m, "rules of the other workspace", other, map[string]driver.FirewallRuleRange{"r": theirs})

	// A replace of the workspace keeps its rules; the delete of its group
	// takes them along.
	_, _, err = m.CreateOrUpdateWorkspace(ctx, other, &driver.WorkspaceInput{Location: "westus"})
	requireNoError(t, err)
	assertRules(t, m, "rules after a replace", other, map[string]driver.FirewallRuleRange{"r": theirs})

	requireNoError(t, m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "rg"}))

	_, _, err = m.CreateOrUpdateWorkspace(ctx, other, &driver.WorkspaceInput{Location: "eastus"})
	requireNoError(t, err)
	assertRules(t, m, "rules of a new workspace", other, map[string]driver.FirewallRuleRange{})
}

func TestReplaceAllFirewallRules(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)
	a, b := addressRange("10.0.0.1", "10.0.0.9"), addressRange("10.1.0.1", "10.1.0.9")

	putRule(t, m, wsRef(), "old", a)
	putRule(t, m, wsRef(), "Kept", a)

	requireNoError(t, m.ReplaceAllFirewallRules(ctx, wsRef(), map[string]driver.FirewallRuleRange{"kept": b, "new": b}))

	want := map[string]driver.FirewallRuleRange{"Kept": b, "new": b}
	assertRules(t, m, "replaced rules", wsRef(), want)

	err := m.ReplaceAllFirewallRules(ctx, wsRef(), map[string]driver.FirewallRuleRange{"x": a, "X": b})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("one name twice: error %v, want InvalidArgument", err)
	}

	err = m.ReplaceAllFirewallRules(ctx, driver.WorkspaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "gone"}, nil)
	assertNotFound(t, "missing workspace", err, driver.ReasonParentNotFound, "workspace not found: gone")
	assertRules(t, m, "rules after refusals", wsRef(), want)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := New()
	requireNoError(t, restored.Restore(ctx, seg))
	assertRules(t, restored, "rules after a restore", wsRef(), want)

	requireNoError(t, m.ReplaceAllFirewallRules(ctx, wsRef(), nil))
	assertRules(t, m, "rules after a replace by none", wsRef(), map[string]driver.FirewallRuleRange{})
}
