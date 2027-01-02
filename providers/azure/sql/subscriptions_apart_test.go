package sql

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// A server name is global: another subscription can't create it, and reaches
// neither the server nor what is under it.
func TestServerNameOfAnotherSubscription(t *testing.T) {
	m := New(config.NewOptions(config.WithAzureSubscriptions("sub-b")))
	ctxA := scope.WithSubscription(context.Background(), "sub-a")
	ctxB := scope.WithSubscription(context.Background(), "sub-b")

	at := func(sub string) scope.Scope { return scope.Scope{Subscription: sub, ResourceGroup: "rg"} }

	cfgA := validServerConfig("srv")
	cfgA.Scope = at("sub-a")

	if _, err := m.CreateCluster(ctxA, cfgA); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateFirewallRule(ctxA, rdsdriver.FirewallRuleConfig{
		Server: "srv", Name: "r", StartIPAddress: "10.0.0.1", EndIPAddress: "10.0.0.2",
	}); err != nil {
		t.Fatal(err)
	}

	cfgB := validServerConfig("srv")
	cfgB.Scope = at("sub-b")

	_, err := m.CreateCluster(ctxB, cfgB)
	if !cerrors.IsFailedPrecondition(err) {
		t.Errorf("create in the second subscription: %v, want FailedPrecondition", err)
	}

	if _, err := m.DescribeClusters(ctxB, []string{"srv"}); !cerrors.IsNotFound(err) {
		t.Errorf("get server: %v, want NotFound", err)
	}

	if _, err := m.GetFirewallRule(ctxB, "srv", "r"); !cerrors.IsNotFound(err) {
		t.Errorf("get child: %v, want NotFound", err)
	}

	if _, err := m.ListFirewallRules(ctxB, "srv"); !cerrors.IsNotFound(err) {
		t.Errorf("list children: %v, want NotFound", err)
	}

	if err := m.DeleteFirewallRule(ctxB, "srv", "r"); !cerrors.IsNotFound(err) {
		t.Errorf("delete child: %v, want NotFound", err)
	}

	if err := m.DeleteCluster(ctxB, "srv"); !cerrors.IsNotFound(err) {
		t.Errorf("delete server: %v, want NotFound", err)
	}

	if _, err := m.GetFirewallRule(ctxA, "srv", "r"); err != nil {
		t.Errorf("the owner's child is gone: %v", err)
	}
}
