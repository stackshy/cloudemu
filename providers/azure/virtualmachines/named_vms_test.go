package virtualmachines

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestFindVM(t *testing.T) {
	m := newTestMock()

	insts, err := m.RunInstances(t.Context(), driver.InstanceConfig{
		ImageID: "img", InstanceType: "Standard_B1s", ResourceGroup: "rg", Region: "westus", Tags: map[string]string{armNameTag: "vm"},
	}, 1)
	if err != nil {
		t.Fatal(err)
	}

	for _, rg := range []string{"", "RG"} {
		if vm, err := m.FindVM(t.Context(), rg, "VM"); err != nil || vm.ID != insts[0].ID {
			t.Errorf("group %q: %+v, %v", rg, vm, err)
		}
	}

	_, err = m.FindVM(t.Context(), "other", "vm")
	wantCode(t, err, cerrors.NotFound)

	ext, _, err := m.PutVMExtension(t.Context(), insts[0].ID, driver.AzureVMExtension{Name: "e"})
	if err != nil || ext.Location != "westus" {
		t.Errorf("extension %+v (%v), want it in the region of the machine", ext, err)
	}

	if err := m.TerminateInstances(t.Context(), []string{insts[0].ID}); err != nil {
		t.Fatal(err)
	}

	_, err = m.FindVM(t.Context(), "rg", "vm")
	wantCode(t, err, cerrors.NotFound)
}

func TestDiskByID(t *testing.T) {
	const compute = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Compute/disks/"

	m := newTestMock()
	m.volumes.Set("v", &driver.VolumeInfo{ID: "v", Tags: map[string]string{diskNameTag: "d", rgTag: "rg"}})

	if v, err := m.DiskByID(t.Context(), compute+"d"); err != nil || v.ID != "v" {
		t.Errorf("disk %+v, %v", v, err)
	}

	_, err := m.DiskByID(t.Context(), compute+"ghost")
	wantCode(t, err, cerrors.NotFound)

	_, err = m.DiskByID(t.Context(), "nope")
	wantCode(t, err, cerrors.InvalidArgument)
}

// TestScaleSetLookupAndDefaults finds a scale set by name and gives one from an
// older state the values that a create fills in.
func TestScaleSetLookupAndDefaults(t *testing.T) {
	m := newTestMock()
	m.scaleSets.Set("k", &driver.ScaleSet{Name: "s", ResourceGroup: "rg", Instances: []driver.ScaleSetVM{{InstanceID: "0"}}})

	state, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := newTestMock()
	if err := restored.Restore(t.Context(), state); err != nil {
		t.Fatal(err)
	}

	s, err := restored.GetScaleSet(t.Context(), "any", "RG", "S")
	if err != nil {
		t.Fatal(err)
	}

	want := driver.ScaleSetVM{InstanceID: "0", ProvisioningState: "Succeeded", PowerState: scaleSetVMRunning}
	if s.Location != defaultLocation || s.Instances[0] != want {
		t.Errorf("restored scale set %+v", s)
	}

	_, err = restored.GetScaleSet(t.Context(), "", "other", "s")
	wantCode(t, err, cerrors.NotFound)
}
