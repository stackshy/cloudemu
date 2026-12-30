package librarytest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	lockdriver "github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// A library user who deletes a resource group loses what is in it, as over
// HTTP, and nothing of another group.
func TestAzureResourceGroupCascade(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	for _, rg := range []string{"rg-gone", "rg-kept"} {
		p.ResourceGroups.Put(p.SubscriptionID, rg, map[string]any{"location": "eastus"})

		if _, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, rg, "cascade.test", pddriver.PrivateZone{Location: "global"}); err != nil {
			t.Fatal(err)
		}

		if _, err := p.VNet.CreateVPC(ctx, netdriver.VPCConfig{
			CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"cloudemu:azureVNetResourceGroup": rg},
		}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := p.ResourceGroups.DeleteResourceGroup(ctx, p.SubscriptionID, "rg-gone"); err != nil {
		t.Fatal(err)
	}

	if _, err := p.PrivateDNS.GetPrivateZone(ctx, "rg-gone", "cascade.test"); !cerrors.IsNotFound(err) {
		t.Errorf("zone of the deleted group: %v, want NotFound", err)
	}

	if _, err := p.PrivateDNS.GetPrivateZone(ctx, "rg-kept", "cascade.test"); err != nil {
		t.Errorf("zone of the other group: %v", err)
	}

	vnets, err := p.VNet.DescribeVPCs(ctx, nil)
	if err != nil || len(vnets) != 1 || vnets[0].Tags["cloudemu:azureVNetResourceGroup"] != "rg-kept" {
		t.Errorf("networks after the delete = %+v, %v; want the one of rg-kept", vnets, err)
	}
}

// A library user who deletes a resource loses what other services kept on it, as
// over HTTP: its tags at scope, locks, diagnostic settings and event
// subscriptions.
func TestAzureDeleteRemovesExtensions(t *testing.T) {
	const rg, zone = "rg-ext", "ext.test"

	ctx := context.Background()
	p := cloudemu.NewAzure()
	group := "/subscriptions/" + p.SubscriptionID + "/resourceGroups/" + rg
	id := group + "/providers/Microsoft.Network/privateDnsZones/" + zone
	workspace := group + "/providers/Microsoft.OperationalInsights/workspaces/w"

	p.ResourceGroups.Put(p.SubscriptionID, rg, map[string]any{"location": "eastus"})

	if _, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, rg, zone, pddriver.PrivateZone{Location: "global"}); err != nil {
		t.Fatal(err)
	}

	p.ScopeTags.Set(id, map[string]string{"team": "a"})
	p.PropertyOverlay.Capture(id, map[string]any{"extra": "x"})

	if _, _, err := p.ManagementLocks.CreateOrUpdateLock(ctx, lockdriver.Lock{Scope: id, Name: "l", Level: "CanNotDelete"}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := p.Insights.CreateOrUpdateDiagnosticSetting(ctx, id, "d", map[string]any{"workspaceId": workspace}); err != nil {
		t.Fatal(err)
	}

	if err := p.PrivateDNS.DeletePrivateZone(ctx, rg, zone); err != nil {
		t.Fatal(err)
	}

	if got := p.ScopeTags.Get(id); len(got) != 0 {
		t.Errorf("tags at the deleted zone = %v", got)
	}

	if got := p.PropertyOverlay.Lookup(id); got != nil {
		t.Errorf("properties of the deleted zone = %v", got)
	}

	if got, err := p.ManagementLocks.ListLocksAtScope(ctx, id); err != nil || len(got) != 0 {
		t.Errorf("locks on the deleted zone = %v, %v", got, err)
	}

	if got, err := p.Insights.ListDiagnosticSettings(ctx, id); err != nil || len(got) != 0 {
		t.Errorf("diagnostic settings of the deleted zone = %v, %v", got, err)
	}
}

// TestAzureMoveResources: a library user moves a storage account to another
// resource group. Its tags, locks, settings and properties follow it, and a
// resource whose type cannot move is refused.
func TestAzureMoveResources(t *testing.T) {
	const account = "libmove1"

	ctx := context.Background()
	p := cloudemu.NewAzure()
	root := "/subscriptions/" + p.SubscriptionID + "/resourceGroups/"
	was := root + "rg-from/providers/Microsoft.Storage/storageAccounts/" + account
	now := root + "rg-into/providers/Microsoft.Storage/storageAccounts/" + account

	for _, g := range []string{"rg-from", "rg-into"} {
		p.ResourceGroups.Put(p.SubscriptionID, g, map[string]any{"location": "eastus"})
	}

	if _, err := p.BlobStorage.CreateStorageAccount(ctx, storagedriver.StorageAccountRef{
		Name: account, Subscription: p.SubscriptionID, ResourceGroup: "rg-from",
	}); err != nil {
		t.Fatal(err)
	}

	p.ScopeTags.Set(was, map[string]string{"team": "a"})
	p.PropertyOverlay.Capture(was, map[string]any{"extra": "x"})

	if _, _, err := p.ManagementLocks.CreateOrUpdateLock(ctx, lockdriver.Lock{Scope: was, Name: "l", Level: "CanNotDelete"}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, "rg-from", "stay.test", pddriver.PrivateZone{Location: "global"}); err != nil {
		t.Fatal(err)
	}

	zone := root + "rg-from/providers/Microsoft.Network/privateDnsZones/stay.test"
	if err := p.ResourceGroups.Move(ctx, p.SubscriptionID, "rg-from", root+"rg-into", []string{was, zone}, false); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("move of a private zone = %v, want FailedPrecondition", err)
	}

	for _, validateOnly := range []bool{true, false} {
		if err := p.ResourceGroups.Move(ctx, p.SubscriptionID, "rg-from", root+"rg-into", []string{was}, validateOnly); err != nil {
			t.Fatal(err)
		}
	}

	got, err := p.BlobStorage.GetStorageAccount(ctx, account)
	if err != nil || got.ResourceGroup != "rg-into" {
		t.Errorf("account after the move = %+v, %v", got, err)
	}

	if tags := p.ScopeTags.Get(now); tags["team"] != "a" || len(p.ScopeTags.Get(was)) != 0 {
		t.Errorf("tags after the move = %v, at the old id %v", tags, p.ScopeTags.Get(was))
	}

	if props := p.PropertyOverlay.Lookup(now); props["extra"] != "x" {
		t.Errorf("properties after the move = %v", props)
	}

	if locks, err := p.ManagementLocks.ListLocksAtScope(ctx, now); err != nil || len(locks) != 1 {
		t.Errorf("locks after the move = %v, %v", locks, err)
	}
}

// A library user who names a subscription that does not exist gets ARM's
// error, as over HTTP.
func TestAzureUnknownSubscriptionRejected(t *testing.T) {
	servetest.Expect(t, nil, "resource group in an unknown subscription", func() error {
		_, err := cloudemu.NewAzure().ResourceGroups.CreateOrUpdateResourceGroup(context.Background(),
			"unknown-subscription", "rg", map[string]any{"location": "eastus"})
		if err == nil {
			return errors.New("the group was created")
		}

		if !cerrors.IsNotFound(err) || cerrors.ReasonOf(err) != "SubscriptionNotFound" {
			return fmt.Errorf("got %w, want SubscriptionNotFound", err)
		}

		return nil
	})
}

// A library user who names a project that does not exist gets an error, as over
// HTTP.
func TestGCPUnknownProjectRejected(t *testing.T) {
	servetest.Expect(t, nil, "topic in an unknown project", func() error {
		_, err := cloudemu.NewGCP().PubSub.CreateQueue(scope.WithProject(context.Background(), "nope-project"), mqdriver.QueueConfig{Name: "t"})
		if err == nil {
			return errors.New("the topic was created")
		}

		if !cerrors.IsNotFound(err) || cerrors.ReasonOf(err) != "ProjectNotFound" {
			return fmt.Errorf("got %w, want ProjectNotFound", err)
		}

		return nil
	})
}
