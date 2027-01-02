package azure_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	agdriver "github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
	fwdriver "github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	fddriver "github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Calls of library code that name no subscription, or one that does not exist.

// TestPurgeWithoutASubscription: a purge whose scope names no subscription
// deletes the group in all of them, whatever subscription its context names.
func TestPurgeWithoutASubscription(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-a", "sub-b"))
	services := map[string]interface {
		Holds(ctx context.Context, in scope.Scope) (string, error)
		Purge(ctx context.Context, in scope.Scope) error
	}{
		"application gateway": p.AppGateway.Mock, "data factory": p.DataFactory.Mock, "firewall": p.Firewall.Mock,
		"front door": p.FrontDoor.Mock, "load balancer": p.LB.Mock, "private dns": p.PrivateDNS.Mock, "network": p.VNet.Mock,
	}

	for _, sub := range []string{"sub-a", "sub-b"} {
		ctx := scope.WithSubscription(context.Background(), sub)

		_, _, err := p.AppGateway.CreateOrUpdateAzureApplicationGateway(ctx, "rg", "r", agdriver.AzureAppGateway{})
		noError(t, err)
		_, _, err = p.DataFactory.CreateOrUpdateFactory(ctx, dfdriver.FactoryConfig{ResourceGroup: "rg", Name: "adf", Location: "eastus"})
		noError(t, err)
		_, _, err = p.Firewall.CreateOrUpdateAzureFirewall(ctx, "rg", "r", fwdriver.AzureFirewall{})
		noError(t, err)
		_, _, err = p.Firewall.CreateOrUpdateFirewallPolicy(ctx, "rg", "r", fwdriver.FirewallPolicy{})
		noError(t, err)
		_, _, err = p.FrontDoor.CreateOrUpdateProfile(ctx, "rg", "r", fddriver.AzureFrontDoorProfile{})
		noError(t, err)
		_, err = p.LB.CreateOrUpdateAzureLoadBalancer(ctx, "rg", "r", lbdriver.AzureLoadBalancer{})
		noError(t, err)
		_, _, err = p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, "rg", "r.test", pddriver.PrivateZone{})
		noError(t, err)
		p.VNet.PutAzureApplicationSecurityGroup(ctx, netdriver.AzureApplicationSecurityGroup{ResourceGroup: "rg", Name: "r"})
		putNIC(t, p, ctx)
	}

	ctxA := scope.WithSubscription(context.Background(), "sub-a")

	for name, s := range services {
		noError(t, s.Purge(ctxA, scope.Scope{ResourceGroup: "rg"}))

		if id, err := s.Holds(ctxA, scope.Scope{ResourceGroup: "rg"}); id != "" || err != nil {
			t.Errorf("%s after the purge: holds %q, %v", name, id, err)
		}
	}
}

// TestDeleteDropsNetworkTagsInItsSubscription: a delete without a subscription
// takes the security group of sub-b, and the tags kept on it go too.
func TestDeleteDropsNetworkTagsInItsSubscription(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-b"))
	ctxB := scope.WithSubscription(context.Background(), "sub-b")

	p.VNet.PutAzureApplicationSecurityGroup(ctxB, netdriver.AzureApplicationSecurityGroup{ResourceGroup: "rg", Name: "asg"})

	const id = "/subscriptions/sub-b/resourceGroups/rg/providers/Microsoft.Network/applicationSecurityGroups/asg"

	p.ScopeTags.Set(id, map[string]string{"k": "v"})

	if !p.VNet.DeleteAzureApplicationSecurityGroup(context.Background(), "rg", "asg") {
		t.Fatal("the group of sub-b was not deleted")
	}

	if got := p.ScopeTags.Get(id); len(got) != 0 {
		t.Errorf("tags after the delete: %v", got)
	}
}

// TestPoolOfAnUnknownSubscription: library code may use a subscription that
// does not exist. Its interface joins the load balancer of that subscription
// and not the one of the same name in the default subscription.
func TestPoolOfAnUnknownSubscription(t *testing.T) {
	p := azure.New()
	ctx := context.Background()
	ctxX := scope.WithSubscription(ctx, "sub-x")

	for _, c := range []context.Context{ctx, ctxX} {
		_, err := p.LB.CreateOrUpdateAzureLoadBalancer(c, "rg", "lb", lbdriver.AzureLoadBalancer{BackendPools: []string{"pool"}})
		noError(t, err)
	}

	putNIC(t, p, ctxX, "/subscriptions/sub-x/resourceGroups/rg/providers/Microsoft.Network/loadBalancers/lb/backendAddressPools/pool")

	if err := p.LB.DeleteAzureLoadBalancer(ctxX, "rg", "lb"); err == nil {
		t.Error("the load balancer in use was deleted")
	}

	noError(t, p.LB.DeleteAzureLoadBalancer(ctx, "rg", "lb"))
}

// TestServerStoredWithOnlyAGroup: a server that library code made with a group
// and no subscription is updated by a create of that group, and refused for another.
func TestServerStoredWithOnlyAGroup(t *testing.T) {
	p := azure.New()
	ctx := context.Background()

	_, err := p.SQL.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:                 "srv",
		Location:           "eastus",
		MasterUsername:     "admin",
		MasterUserPassword: "Sup3rs3cret!",
		Scope:              scope.Scope{ResourceGroup: "rg"},
	})
	noError(t, err)

	_, err = p.SQL.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv", Scope: scope.Scope{Subscription: "sub-a", ResourceGroup: "rg"}})
	if !cerrors.IsAlreadyExists(err) {
		t.Errorf("create in the same group: %v, want AlreadyExists", err)
	}

	_, err = p.SQL.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv", Scope: scope.Scope{Subscription: "sub-a", ResourceGroup: "other"}})
	if !cerrors.IsFailedPrecondition(err) {
		t.Errorf("create in another group: %v, want FailedPrecondition", err)
	}
}

// TestVMKeepsItsInterface: a VM holds the interface of sub-b through a
// reference without a subscription. An update with the same reference keeps it,
// also when the default subscription has one of that name by then, and an id of
// the other one swaps them.
func TestVMKeepsItsInterface(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-b"))
	ctx := context.Background()
	ctxB := scope.WithSubscription(ctx, "sub-b")
	ctxDefault := scope.WithSubscription(ctx, config.NewOptions().AccountID)

	putNIC(t, p, ctxB)

	cfg := computedriver.InstanceConfig{
		ImageID: "i", InstanceType: "Standard_B1s", ResourceGroup: "rg",
		NetworkInterfaces: []computedriver.AzureNICRef{{ResourceGroup: "rg", Name: "nic"}},
	}

	vms, err := p.VirtualMachines.RunInstances(ctx, cfg, 1)
	noError(t, err)

	putNIC(t, p, ctxDefault)
	noError(t, p.VirtualMachines.UpdateInstance(ctx, vms[0].ID, cfg))

	check := func(when, wantID string, ofDefault, ofB bool) {
		t.Helper()

		got, err := p.VirtualMachines.DescribeInstances(ctx, []string{vms[0].ID}, nil)
		noError(t, err)

		if ids := got[0].NetworkInterfaceIDs; len(ids) != 1 || ids[0] != wantID {
			t.Errorf("%s: the VM reports %v, want %s", when, ids, wantID)
		}

		for c, want := range map[context.Context]bool{ctxDefault: ofDefault, ctxB: ofB} {
			nic, err := p.VNet.GetNetworkInterface(c, "rg", "nic")
			noError(t, err)

			if held := nic.VirtualMachineID != ""; held != want {
				t.Errorf("%s: interface of %q attached = %t, want %t", when, nic.Subscription, held, want)
			}
		}
	}

	check("same reference", nicIn("sub-b"), false, true)

	own := nicIn(config.NewOptions().AccountID)
	cfg.NetworkInterfaces, cfg.NetworkInterfaceIDs = nil, []string{own}
	noError(t, p.VirtualMachines.UpdateInstance(ctx, vms[0].ID, cfg))
	check("id of the default subscription", own, true, false)
}

// TestEndpointRecordOfAnUnknownSubscription: an endpoint in a subscription that
// does not exist has its record in the zone of that subscription. When its zone
// group goes, the record goes, whatever the endpoints of the default one keep.
func TestEndpointRecordOfAnUnknownSubscription(t *testing.T) {
	p := azure.New()
	ctx := context.Background()
	ctxX := scope.WithSubscription(ctx, "sub-x")

	// The default one first: a call that names no subscription means the zone of
	// another one when the default has none.
	for _, sub := range []string{config.NewOptions().AccountID, "sub-x"} {
		c := ctx
		if sub == "sub-x" {
			c = ctxX
		}

		_, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(c, "rg", "zone.test", pddriver.PrivateZone{})
		noError(t, err)

		vnet, err := p.VNet.CreateVPC(c, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		noError(t, err)

		subnet, err := p.VNet.CreateSubnet(c, netdriver.SubnetConfig{VPCID: vnet.ID, CIDRBlock: "10.0.0.0/24"})
		noError(t, err)

		p.VNet.PutAzurePrivateEndpoint(c, netdriver.AzurePrivateEndpoint{
			ResourceGroup: "rg", Name: "pe", SubnetID: subnet.ID,
			PrivateLinkServiceConnections: []netdriver.AzurePrivateLinkServiceConnection{{Name: "c", PrivateLinkServiceID: "/x/target"}},
		})

		_, _, err = p.VNet.PutAzurePrivateDNSZoneGroup(c, "rg", "pe", netdriver.AzurePrivateDNSZoneGroup{
			Name: "default", Configs: []netdriver.AzurePrivateDNSZoneConfig{{
				Name:             "z",
				PrivateDNSZoneID: "/subscriptions/" + sub + "/resourceGroups/rg/providers/Microsoft.Network/privateDnsZones/zone.test",
			}},
		})
		noError(t, err)

		_, err = p.PrivateDNS.GetRecordSet(c, "rg", "zone.test", "A", "target")
		noError(t, err)
	}

	noError(t, p.VNet.DeleteAzurePrivateDNSZoneGroup(ctxX, "rg", "pe", "default"))

	if rs, err := p.PrivateDNS.GetRecordSet(ctxX, "rg", "zone.test", "A", "target"); !cerrors.IsNotFound(err) {
		t.Errorf("record of the removed group: %v %v, want NotFound", rs, err)
	}

	_, err := p.PrivateDNS.GetRecordSet(ctx, "rg", "zone.test", "A", "target")
	noError(t, err)
}
