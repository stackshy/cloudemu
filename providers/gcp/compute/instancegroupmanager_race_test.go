package compute

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestUpdateMIGDuringDelete deletes the group while an update of it is being
// computed. The delete wins: the update gets NotFound and the group stays gone.
func TestUpdateMIGDuringDelete(t *testing.T) {
	m := newTestMock()

	if err := m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "g", Zone: testZone, TargetSize: 1}); err != nil {
		t.Fatal(err)
	}

	err := m.UpdateInstanceGroupManagerGCP(t.Context(), "", testZone, "g", func(igm driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
		igm.BaseInstanceName = "vm"

		return igm, m.DeleteInstanceGroupManagerGCP(t.Context(), "", testZone, "g")
	})

	if g, getErr := m.GetInstanceGroupManagerGCP(t.Context(), "", testZone, "g"); !cerrors.IsNotFound(err) || !cerrors.IsNotFound(getErr) {
		t.Fatalf("update after a delete: err %v, group %v, want NotFound and no group", err, g)
	}
}

// TestUpdateMIGDuringResize resizes the group while an update of its base name
// is being computed. The update runs again on the resized group, so both stay.
func TestUpdateMIGDuringResize(t *testing.T) {
	m := newTestMock()

	if err := m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "g", Zone: testZone, TargetSize: 1}); err != nil {
		t.Fatal(err)
	}

	edits := 0

	err := m.UpdateInstanceGroupManagerGCP(t.Context(), "", testZone, "g", func(igm driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
		igm.BaseInstanceName = "vm"

		if edits++; edits > 1 {
			return igm, nil
		}

		return igm, m.ResizeInstanceGroupManagerGCP(t.Context(), "", testZone, "g", 5)
	})
	if err != nil {
		t.Fatal(err)
	}

	if g, err := m.GetInstanceGroupManagerGCP(t.Context(), "", testZone, "g"); err != nil || g.TargetSize != 5 || g.BaseInstanceName != "vm" {
		t.Fatalf("group %+v, err %v, want the resize to 5 and the new name", g, err)
	}
}
