package virtualmachines

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestPlacementResourcesSurviveSnapshotAndPurge(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.PutProximityPlacementGroup(ctx, driver.AzureProximityPlacementGroup{
		Name: "ppg", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus", Zones: []string{"1"},
		VMSizes: []string{"Standard_D2s_v3"},
	}); err != nil {
		t.Fatal(err)
	}

	des, err := src.PutDiskEncryptionSet(ctx, driver.AzureDiskEncryptionSet{
		Name: "des", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus",
		Identity:  &driver.ManagedIdentity{Type: "SystemAssigned"},
		ActiveKey: driver.AzureDiskEncryptionKey{KeyURL: "https://kv.vault.azure.net/keys/k/v1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if des.EncryptionType != "EncryptionAtRestWithCustomerKey" || des.Identity.PrincipalID == "" || des.Identity.TenantID == "" {
		t.Errorf("defaults/identity not applied: %+v", des)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err = dst.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	ppg, err := dst.GetProximityPlacementGroup(ctx, "S1", "RG1", "PPG")
	if err != nil || ppg.Type != "Standard" || len(ppg.Zones) != 1 || len(ppg.VMSizes) != 1 {
		t.Errorf("ppg after restore: %+v, %v", ppg, err)
	}

	back, err := dst.GetDiskEncryptionSet(ctx, "s1", "rg1", "des")
	if err != nil || back.Identity.PrincipalID != des.Identity.PrincipalID {
		t.Errorf("des after restore: %+v, %v", back, err)
	}

	if err = dst.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg1"}); err != nil {
		t.Fatal(err)
	}

	if _, err = dst.GetProximityPlacementGroup(ctx, "s1", "rg1", "ppg"); err == nil {
		t.Error("ppg survived its group's purge")
	}

	if _, err = dst.GetDiskEncryptionSet(ctx, "s1", "rg1", "des"); err == nil {
		t.Error("des survived its group's purge")
	}
}

func TestPlacementResourceValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.PutProximityPlacementGroup(ctx, driver.AzureProximityPlacementGroup{Name: "p", Type: "Bogus"}); err == nil {
		t.Error("unknown ppg type accepted")
	}

	if _, err := m.PutDiskEncryptionSet(ctx, driver.AzureDiskEncryptionSet{Name: "d", EncryptionType: "Bogus"}); err == nil {
		t.Error("unknown encryption type accepted")
	}

	if err := m.DeleteProximityPlacementGroup(ctx, "s", "rg", "none"); err == nil {
		t.Error("delete of a missing ppg succeeded")
	}

	if err := m.DeleteDiskEncryptionSet(ctx, "s", "rg", "none"); err == nil {
		t.Error("delete of a missing des succeeded")
	}
}
