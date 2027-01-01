package librarytest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestListenerRulesAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	lb, err := p.ELB.CreateLoadBalancer(ctx, lbdriver.LBConfig{
		Name: "test-lb", Type: "application", Scheme: "internet-facing",
	})
	if err != nil {
		t.Fatal(err)
	}

	tg, err := p.ELB.CreateTargetGroup(ctx, lbdriver.TargetGroupConfig{
		Name: "test-tg", Protocol: "HTTP", Port: 80, VPCID: "vpc-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	li, err := p.ELB.CreateListener(ctx, lbdriver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80, TargetGroupARN: tg.ARN,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create rules with path conditions
	rule1, err := p.ELB.CreateRule(ctx, lbdriver.RuleConfig{
		ListenerARN: li.ARN,
		Priority:    10,
		Conditions:  []lbdriver.RuleCondition{{Field: "path-pattern", Values: []string{"/api/*"}}},
		Actions:     []lbdriver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if rule1.ARN == "" {
		t.Error("expected non-empty rule ARN")
	}

	if rule1.Priority != 10 {
		t.Errorf("expected priority 10, got %d", rule1.Priority)
	}

	_, err = p.ELB.CreateRule(ctx, lbdriver.RuleConfig{
		ListenerARN: li.ARN,
		Priority:    20,
		Conditions:  []lbdriver.RuleCondition{{Field: "host-header", Values: []string{"example.com"}}},
		Actions:     []lbdriver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Describe rules
	rules, err := p.ELB.DescribeRules(ctx, li.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if len(rules) != 2 {
		t.Errorf("expected 2 rules, got %d", len(rules))
	}

	// Delete a rule
	if err := p.ELB.DeleteRule(ctx, rule1.ARN); err != nil {
		t.Fatal(err)
	}

	rules, err = p.ELB.DescribeRules(ctx, li.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if len(rules) != 1 {
		t.Errorf("expected 1 rule after deletion, got %d", len(rules))
	}
}

func TestModifyListenerAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	lb, err := p.ELB.CreateLoadBalancer(ctx, lbdriver.LBConfig{
		Name: "test-lb", Type: "application", Scheme: "internet-facing",
	})
	if err != nil {
		t.Fatal(err)
	}

	tg, err := p.ELB.CreateTargetGroup(ctx, lbdriver.TargetGroupConfig{
		Name: "test-tg", Protocol: "HTTP", Port: 80, VPCID: "vpc-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	li, err := p.ELB.CreateListener(ctx, lbdriver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80, TargetGroupARN: tg.ARN,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Modify port
	if err := p.ELB.ModifyListener(ctx, lbdriver.ModifyListenerInput{
		ListenerARN: li.ARN, Port: 8080,
	}); err != nil {
		t.Fatal(err)
	}

	listeners, err := p.ELB.DescribeListeners(ctx, lb.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if len(listeners) != 1 {
		t.Fatalf("expected 1 listener, got %d", len(listeners))
	}

	if listeners[0].Port != 8080 {
		t.Errorf("expected port 8080, got %d", listeners[0].Port)
	}
}

func TestLBAttributesAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	lb, err := p.ELB.CreateLoadBalancer(ctx, lbdriver.LBConfig{
		Name: "test-lb", Type: "application", Scheme: "internet-facing",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Get default attributes
	attrs, err := p.ELB.GetLBAttributes(ctx, lb.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if attrs.IdleTimeout != 60 {
		t.Errorf("expected default idle timeout 60, got %d", attrs.IdleTimeout)
	}

	// Put custom attributes
	if err := p.ELB.PutLBAttributes(ctx, lb.ARN, lbdriver.LBAttributes{
		IdleTimeout:        120,
		DeletionProtection: true,
		AccessLogsEnabled:  true,
		AccessLogsBucket:   "my-access-logs",
	}); err != nil {
		t.Fatal(err)
	}

	attrs, err = p.ELB.GetLBAttributes(ctx, lb.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if attrs.IdleTimeout != 120 {
		t.Errorf("expected idle timeout 120, got %d", attrs.IdleTimeout)
	}

	if !attrs.DeletionProtection {
		t.Error("expected deletion protection enabled")
	}

	if !attrs.AccessLogsEnabled {
		t.Error("expected access logs enabled")
	}

	if attrs.AccessLogsBucket != "my-access-logs" {
		t.Errorf("expected bucket 'my-access-logs', got %q", attrs.AccessLogsBucket)
	}
}

func TestListenerRulesAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	lb, err := p.LB.CreateLoadBalancer(ctx, lbdriver.LBConfig{
		Name: "test-lb", Type: "application", Scheme: "internet-facing",
	})
	if err != nil {
		t.Fatal(err)
	}

	tg, err := p.LB.CreateTargetGroup(ctx, lbdriver.TargetGroupConfig{
		Name: "test-tg", Protocol: "HTTP", Port: 80, VPCID: "vnet-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	li, err := p.LB.CreateListener(ctx, lbdriver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80, TargetGroupARN: tg.ARN,
	})
	if err != nil {
		t.Fatal(err)
	}

	rule, err := p.LB.CreateRule(ctx, lbdriver.RuleConfig{
		ListenerARN: li.ARN,
		Priority:    10,
		Conditions:  []lbdriver.RuleCondition{{Field: "path-pattern", Values: []string{"/api/*"}}},
		Actions:     []lbdriver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if rule.ARN == "" {
		t.Error("expected non-empty rule ARN")
	}

	rules, err := p.LB.DescribeRules(ctx, li.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if len(rules) != 1 {
		t.Errorf("expected 1 rule, got %d", len(rules))
	}

	if err := p.LB.DeleteRule(ctx, rule.ARN); err != nil {
		t.Fatal(err)
	}

	rules, err = p.LB.DescribeRules(ctx, li.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if len(rules) != 0 {
		t.Errorf("expected 0 rules after deletion, got %d", len(rules))
	}
}

func TestListenerRulesGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	lb, err := p.LB.CreateLoadBalancer(ctx, lbdriver.LBConfig{
		Name: "test-lb", Type: "application", Scheme: "internet-facing",
	})
	if err != nil {
		t.Fatal(err)
	}

	tg, err := p.LB.CreateTargetGroup(ctx, lbdriver.TargetGroupConfig{
		Name: "test-tg", Protocol: "HTTP", Port: 80, VPCID: "vpc-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	li, err := p.LB.CreateListener(ctx, lbdriver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTP", Port: 80, TargetGroupARN: tg.ARN,
	})
	if err != nil {
		t.Fatal(err)
	}

	rule, err := p.LB.CreateRule(ctx, lbdriver.RuleConfig{
		ListenerARN: li.ARN,
		Priority:    10,
		Conditions:  []lbdriver.RuleCondition{{Field: "path-pattern", Values: []string{"/api/*"}}},
		Actions:     []lbdriver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if rule.ARN == "" {
		t.Error("expected non-empty rule ARN")
	}

	rules, err := p.LB.DescribeRules(ctx, li.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if len(rules) != 1 {
		t.Errorf("expected 1 rule, got %d", len(rules))
	}

	if err := p.LB.DeleteRule(ctx, rule.ARN); err != nil {
		t.Fatal(err)
	}

	rules, err = p.LB.DescribeRules(ctx, li.ARN)
	if err != nil {
		t.Fatal(err)
	}

	if len(rules) != 0 {
		t.Errorf("expected 0 rules after deletion, got %d", len(rules))
	}
}

// azureLinkRG is the resource group of the Azure network link tests below.
const azureLinkRG = "rg-links"

// azureNetworkID is the ARM id of a Microsoft.Network resource of azureLinkRG.
func azureNetworkID(path string) string {
	return "/subscriptions/sub-1/resourceGroups/" + azureLinkRG + "/providers/Microsoft.Network/" + path
}

// azureNICInPool is a NIC config whose one ipConfiguration joins poolID.
func azureNICInPool(poolID string) netdriver.AzureNICConfig {
	return netdriver.AzureNICConfig{Location: "eastus", IPConfigs: []netdriver.AzureIPConfig{{
		Name: "ipc", PrivateIP: "10.0.1.9", AllocationMethod: "Static", LBBackendPoolIDs: []string{poolID},
	}}}
}

// A load balancer read through the library lists the NIC ipConfigurations in
// its backend pools.
func TestAzureLoadBalancerListsNICMembersFromLibrary(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	if _, err := p.LB.CreateOrUpdateAzureLoadBalancer(ctx, azureLinkRG, "lb",
		lbdriver.AzureLoadBalancer{Location: "eastus", BackendPools: []string{"pool"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.VNet.CreateOrUpdateNetworkInterface(ctx, azureLinkRG, "nic",
		azureNICInPool(azureNetworkID("loadBalancers/lb/backendAddressPools/pool"))); err != nil {
		t.Fatal(err)
	}

	servetest.Expect(t, nil, "pool members", func() error {
		lb, err := p.LB.GetAzureLoadBalancer(ctx, azureLinkRG, "lb")
		if err != nil {
			return err
		}

		want := lbdriver.AzureLBPoolMember{
			Subscription: config.NewOptions().AccountID, ResourceGroup: azureLinkRG, NetworkInterface: "nic", IPConfiguration: "ipc",
		}
		if got := lb.PoolMembers["pool"]; len(got) != 1 || got[0] != want {
			return fmt.Errorf("pool members = %v, want %v", got, want)
		}

		return nil
	})
}

// A NIC that names a backend pool that does not exist is refused in the
// library with the reason ARM shows, and nothing is stored.
func TestAzureNICRejectsMissingPoolFromLibrary(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	servetest.Expect(t, nil, "missing pool", func() error {
		_, err := p.VNet.CreateOrUpdateNetworkInterface(ctx, azureLinkRG, "nic",
			azureNICInPool(azureNetworkID("loadBalancers/ghost/backendAddressPools/pool")))
		if err == nil {
			return errors.New("accepted a missing pool")
		}

		if cerrors.ReasonOf(err) != "InvalidResourceReference" {
			return fmt.Errorf("reason = %q (%w), want InvalidResourceReference", cerrors.ReasonOf(err), err)
		}

		if _, err = p.VNet.GetNetworkInterface(ctx, azureLinkRG, "nic"); !cerrors.IsNotFound(err) {
			return fmt.Errorf("the refused NIC was stored: %w", err)
		}

		return nil
	})
}
