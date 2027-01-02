package azure_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	agdriver "github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
	fwdriver "github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
	searchdriver "github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestDeleteDropsTagsInItsSubscription: a library caller that names no
// subscription deletes the gateway of sub-b, and the tags kept on it go too.
func TestDeleteDropsTagsInItsSubscription(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-b"))

	_, _, err := p.AppGateway.CreateOrUpdateAzureApplicationGateway(
		scope.WithSubscription(context.Background(), "sub-b"), "rg", "agw", agdriver.AzureAppGateway{})
	noError(t, err)

	const id = "/subscriptions/sub-b/resourceGroups/rg/providers/Microsoft.Network/applicationGateways/agw"

	p.ScopeTags.Set(id, map[string]string{"k": "v"})
	noError(t, p.AppGateway.DeleteAzureApplicationGateway(context.Background(), "rg", "agw"))

	if got := p.ScopeTags.Get(id); len(got) != 0 {
		t.Errorf("tags after the delete: %v", got)
	}
}

// TestIdentityPerSubscription: a system-assigned identity belongs to one
// resource, so a twin in another subscription has another principal.
func TestIdentityPerSubscription(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-a", "sub-b"))
	factories, connectors := map[string]string{}, map[string]string{}

	for _, sub := range []string{"sub-a", "sub-b", "SUB-B"} {
		ctx := scope.WithSubscription(context.Background(), sub)

		f, _, err := p.DataFactory.CreateOrUpdateFactory(ctx, dfdriver.FactoryConfig{
			ResourceGroup: "rg", Name: "adf", Location: "eastus", Identity: &dfdriver.ManagedIdentity{Type: "SystemAssigned"},
		})
		noError(t, err)

		ac, err := p.Databricks.CreateOrUpdateAccessConnector(ctx, dbxdriver.AccessConnectorConfig{
			ResourceGroup: "rg", Name: "ac", Location: "eastus", Identity: &dbxdriver.ManagedIdentity{Type: "SystemAssigned"},
		})
		noError(t, err)

		factories[sub], connectors[sub] = f.Identity.PrincipalID, ac.Identity.PrincipalID
	}

	for kind, ids := range map[string]map[string]string{"factory": factories, "access connector": connectors} {
		if ids["sub-a"] == ids["sub-b"] {
			t.Errorf("%s: both subscriptions have the principal %s", kind, ids["sub-a"])
		}

		if ids["sub-b"] != ids["SUB-B"] {
			t.Errorf("%s: principal %s, and %s for the other letter case", kind, ids["sub-b"], ids["SUB-B"])
		}
	}
}

// TestSearchUsageCountsItsSubscription: the usage names the default
// subscription when the caller names none, so it counts only that one.
func TestSearchUsageCountsItsSubscription(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-b"))
	ctx := context.Background()

	for name, c := range map[string]context.Context{"srch-a": ctx, "srch-b": scope.WithSubscription(ctx, "sub-b")} {
		_, err := p.Search.CreateService(c, searchdriver.ServiceConfig{
			Name: name, ResourceGroup: "rg", Location: "eastus", SKUName: "standard",
		})
		noError(t, err)
	}

	got, err := p.Search.GetUsageBySubscriptionSKU(ctx, "eastus", "standard")
	noError(t, err)

	if got.CurrentValue != 1 {
		t.Errorf("usage of %s = %d, want 1", got.ID, got.CurrentValue)
	}
}

// TestInterfaceIDNamesItsSubscription: a reference without a subscription can
// find an interface outside the default one, and the VM reports the id of that.
func TestInterfaceIDNamesItsSubscription(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-b"))
	ctx := context.Background()
	ctxB := scope.WithSubscription(ctx, "sub-b")

	vnet, err := p.VNet.CreateVPC(ctxB, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	noError(t, err)

	subnet, err := p.VNet.CreateSubnet(ctxB, netdriver.SubnetConfig{VPCID: vnet.ID, CIDRBlock: "10.0.0.0/24"})
	noError(t, err)

	_, err = p.VNet.CreateOrUpdateNetworkInterface(ctxB, "rg", "nic", netdriver.AzureNICConfig{
		IPConfigs: []netdriver.AzureIPConfig{{Name: "ip", SubnetID: subnet.ID}},
	})
	noError(t, err)

	vms, err := p.VirtualMachines.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "i", InstanceType: "Standard_B1s", ResourceGroup: "rg",
		NetworkInterfaces: []computedriver.AzureNICRef{{ResourceGroup: "rg", Name: "nic"}},
	}, 1)
	noError(t, err)

	const want = "/subscriptions/sub-b/resourceGroups/rg/providers/Microsoft.Network/networkInterfaces/nic"
	if got := vms[0].NetworkInterfaceIDs; len(got) != 1 || got[0] != want {
		t.Errorf("interface ids = %v, want %s", got, want)
	}
}

// TestUnscopedInstanceIsTakenOver: a managed instance made by library code
// without a scope answers a create with AlreadyExists, which an ARM PUT turns
// into an update, and not with the refusal for a name of someone else.
func TestUnscopedInstanceIsTakenOver(t *testing.T) {
	p := azure.New()
	ctx := context.Background()

	_, err := p.SQL.CreateManagedInstance(ctx, rdsdriver.ManagedInstanceConfig{Name: "mi", Location: "eastus", SubnetID: "snet"})
	noError(t, err)

	at := rdsdriver.ManagedInstanceConfig{
		Name: "mi", Location: "eastus", SubnetID: "snet", Scope: scope.Scope{Subscription: "s", ResourceGroup: "rg"},
	}

	if _, err := p.SQL.CreateManagedInstance(ctx, at); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create with a scope: %v, want AlreadyExists", err)
	}

	_, err = p.SQL.UpdateManagedInstance(ctx, at)
	noError(t, err)

	at.Scope.Subscription = "other"

	if _, err := p.SQL.CreateManagedInstance(ctx, at); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("create in another subscription: %v, want FailedPrecondition", err)
	}
}

func nicIn(sub string) string {
	return "/subscriptions/" + sub + "/resourceGroups/rg/providers/Microsoft.Network/networkInterfaces/nic"
}

// putNIC creates the interface rg/nic on a network of its own, in the backend
// pools that are named.
func putNIC(t *testing.T, p *azure.Provider, ctx context.Context, pools ...string) {
	t.Helper()

	vnet, err := p.VNet.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	noError(t, err)

	subnet, err := p.VNet.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: vnet.ID, CIDRBlock: "10.0.0.0/24"})
	noError(t, err)

	_, err = p.VNet.CreateOrUpdateNetworkInterface(ctx, "rg", "nic", netdriver.AzureNICConfig{
		IPConfigs: []netdriver.AzureIPConfig{{Name: "ip", SubnetID: subnet.ID, LBBackendPoolIDs: pools}},
	})
	noError(t, err)
}

// TestReferenceToASubscriptionAddedLater: a subscription that a seed adds
// counts like a configured one when an id names it.
func TestReferenceToASubscriptionAddedLater(t *testing.T) {
	p := azure.New()

	_, err := p.Subscriptions.CreateSubscription(context.Background(), "sub-b")
	noError(t, err)
	putNIC(t, p, scope.WithSubscription(context.Background(), "sub-b"))

	a := &netdriver.Attachment{InstanceID: "vm", NetworkInterfaceIDs: []string{nicIn("sub-b")}}
	noError(t, p.VNet.Attach(context.Background(), a))

	if a.SubnetID == "" {
		t.Error("the interface of the added subscription was not found")
	}
}

// TestInterfaceIDIsTakenLiterally: an id of the default subscription does not
// fall back to an interface of that name in another one.
func TestInterfaceIDIsTakenLiterally(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-b"))
	ctxB := scope.WithSubscription(context.Background(), "sub-b")
	putNIC(t, p, ctxB)

	_, err := p.VirtualMachines.RunInstances(context.Background(), computedriver.InstanceConfig{
		ImageID: "i", InstanceType: "Standard_B1s", ResourceGroup: "rg", NetworkInterfaceIDs: []string{nicIn(config.NewOptions().AccountID)},
	}, 1)
	if cerrors.ReasonOf(err) != netdriver.AzureReasonNICNotFound {
		t.Errorf("run = %v, want %s", err, netdriver.AzureReasonNICNotFound)
	}

	nic, err := p.VNet.GetNetworkInterface(ctxB, "rg", "nic")
	noError(t, err)

	if nic.VirtualMachineID != "" {
		t.Errorf("the interface of sub-b is attached to %q", nic.VirtualMachineID)
	}
}

// TestUpdateKeepsTheSubscriptionOfAVM: an update that replaces the tags does not
// move the VM, so its interface is released when it is deleted.
func TestUpdateKeepsTheSubscriptionOfAVM(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-b"))
	ctx := context.Background()
	ctxB := scope.WithSubscription(ctx, "sub-b")
	putNIC(t, p, ctxB)

	vms, err := p.VirtualMachines.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "i", InstanceType: "Standard_B1s", ResourceGroup: "rg", NetworkInterfaceIDs: []string{nicIn("sub-b")},
		Tags: map[string]string{"cloudemu:azureSub": "sub-b", "cloudemu:azureName": "vm"},
	}, 1)
	noError(t, err)

	noError(t, p.VirtualMachines.UpdateInstance(ctx, vms[0].ID, computedriver.InstanceConfig{
		InstanceType: "Standard_B2s", Tags: map[string]string{"env": "dev"},
	}))
	noError(t, p.VirtualMachines.TerminateInstances(ctx, []string{vms[0].ID}))
	noError(t, p.VNet.DeleteNetworkInterface(ctxB, "rg", "nic"))
}

// TestPolicyInUseInAnyLetterCase: ARM ids compare without regard to case.
func TestPolicyInUseInAnyLetterCase(t *testing.T) {
	p := azure.New()
	ctx := context.Background()

	_, _, err := p.Firewall.CreateOrUpdateFirewallPolicy(ctx, "rg", "pol", fwdriver.FirewallPolicy{})
	noError(t, err)

	_, _, err = p.Firewall.CreateOrUpdateAzureFirewall(ctx, "rg", "fw", fwdriver.AzureFirewall{
		FirewallPolicyID: "/Subscriptions/" + config.NewOptions().AccountID +
			"/resourcegroups/RG/providers/microsoft.network/firewallPolicies/pol",
	})
	noError(t, err)

	if err := p.Firewall.DeleteFirewallPolicy(ctx, "rg", "pol"); cerrors.ReasonOf(err) != fwdriver.ReasonPolicyInUse {
		t.Errorf("delete = %v, want %s", err, fwdriver.ReasonPolicyInUse)
	}
}
