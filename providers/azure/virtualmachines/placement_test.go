package virtualmachines

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

	if _, err := m.PutProximityPlacementGroup(ctx, driver.AzureProximityPlacementGroup{
		Name: "p", Location: "eastus", Type: "Bogus",
	}); err == nil {
		t.Error("unknown ppg type accepted")
	}

	if _, err := m.PutDiskEncryptionSet(ctx, driver.AzureDiskEncryptionSet{
		Name: "d", Location: "eastus", EncryptionType: "Bogus",
		ActiveKey: driver.AzureDiskEncryptionKey{KeyURL: "https://kv.vault.azure.net/keys/k/v1"},
	}); err == nil {
		t.Error("unknown encryption type accepted")
	}

	if err := m.DeleteProximityPlacementGroup(ctx, "s", "rg", "none"); err == nil {
		t.Error("delete of a missing ppg succeeded")
	}

	if err := m.DeleteDiskEncryptionSet(ctx, "s", "rg", "none"); err == nil {
		t.Error("delete of a missing des succeeded")
	}
}

func TestPlacementRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const base = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Compute/"

	set := driver.AzureAvailabilitySet{
		Name: "as", Subscription: "s", ResourceGroup: "rg", Location: "eastus",
		PlatformFaultDomainCount: 2, PlatformUpdateDomainCount: 5, ProximityPlacementGroupID: base + "proximityPlacementGroups/ppg",
	}

	put := func(change func(*driver.AzureAvailabilitySet)) error {
		s := set
		change(&s)

		_, err := m.PutAvailabilitySet(ctx, s)

		return err
	}
	keep := func(*driver.AzureAvailabilitySet) {}
	run := func(setID, region string) (string, error) {
		got, err := m.RunInstances(ctx, driver.InstanceConfig{ResourceGroup: "rg", Region: region, Tags: map[string]string{
			subTag: "s", armNameTag: "vm", availabilitySetTag: setID,
		}}, 1)
		if err != nil {
			return "", err
		}

		return got[0].ID, nil
	}

	if err := put(keep); !cerrors.IsNotFound(err) {
		t.Errorf("a set in a missing placement group: %v", err)
	}

	if _, err := m.PutProximityPlacementGroup(ctx, driver.AzureProximityPlacementGroup{
		Name: "ppg", Subscription: "s", ResourceGroup: "rg", Location: "eastus",
	}); err != nil {
		t.Fatal(err)
	}

	if err := put(func(s *driver.AzureAvailabilitySet) { s.Location = "" }); cerrors.ReasonOf(err) != driver.AzureReasonLocationRequired {
		t.Errorf("a set without a location: %v", err)
	}

	if err := put(func(s *driver.AzureAvailabilitySet) { s.Location = "westus" }); !cerrors.IsInvalidArgument(err) {
		t.Errorf("a set away from its placement group: %v", err)
	}

	if err := put(keep); err != nil {
		t.Fatal(err)
	}

	err := put(func(s *driver.AzureAvailabilitySet) { s.PlatformFaultDomainCount = 3 })
	if cerrors.ReasonOf(err) != driver.AzureReasonPropertyChangeNotAllowed {
		t.Errorf("a new fault domain count: %v", err)
	}

	if _, err = run("as", "eastus"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("a malformed set id: %v", err)
	}

	if _, err = run(base+"availabilitySets/ghost", "eastus"); cerrors.ReasonOf(err) != driver.AzureReasonNotFound {
		t.Errorf("a missing set: %v", err)
	}

	if _, err = run(base+"availabilitySets/as", "westus"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("a set in another region: %v", err)
	}

	id, err := run(base+"availabilitySets/as", "eastus")
	if err != nil {
		t.Fatal(err)
	}

	err = m.UpdateInstance(ctx, id, driver.InstanceConfig{Tags: map[string]string{armNameTag: "vm"}})
	if cerrors.ReasonOf(err) != driver.AzureReasonPropertyChangeNotAllowed {
		t.Errorf("a VM that leaves its set: %v", err)
	}

	if err = m.DeleteAvailabilitySet(ctx, "s", "rg", "as"); cerrors.ReasonOf(err) != driver.AzureReasonOperationNotAllowed {
		t.Errorf("deleting a set with a VM: %v", err)
	}

	if err = m.DeleteProximityPlacementGroup(ctx, "s", "rg", "ppg"); cerrors.ReasonOf(err) != driver.AzureReasonOperationNotAllowed {
		t.Errorf("deleting a placement group with a set: %v", err)
	}

	if err = m.TerminateInstances(ctx, []string{id}); err != nil {
		t.Fatal(err)
	}

	if err = m.DeleteAvailabilitySet(ctx, "s", "rg", "as"); err != nil {
		t.Error(err)
	}

	if err = m.DeleteProximityPlacementGroup(ctx, "s", "rg", "ppg"); err != nil {
		t.Error(err)
	}
}
