package compute

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// TestUpdateMIGDuringDelete deletes the group while an update of it is being
// computed. The delete wins: the update gets NotFound and the group stays gone.
func TestUpdateMIGDuringDelete(t *testing.T) {
	m := newTestMock()

	if err := m.CreateInstanceGroupManagerGCP(t.Context(), InstanceGroupManager{Name: "g", Zone: "z1", TargetSize: 1}); err != nil {
		t.Fatal(err)
	}

	err := m.UpdateInstanceGroupManagerGCP(t.Context(), "", "z1", "g", func(igm InstanceGroupManager) (InstanceGroupManager, error) {
		igm.BaseInstanceName = "vm"

		return igm, m.DeleteInstanceGroupManagerGCP(t.Context(), "", "z1", "g")
	})

	if _, present := m.GetInstanceGroupManagerGCP("", "z1", "g"); !cerrors.IsNotFound(err) || present {
		t.Fatalf("update after a delete: err %v, group present %v, want NotFound and no group", err, present)
	}
}

// TestUpdateMIGDuringResize resizes the group while an update of its base name
// is being computed. The update runs again on the resized group, so both stay.
func TestUpdateMIGDuringResize(t *testing.T) {
	m := newTestMock()

	if err := m.CreateInstanceGroupManagerGCP(t.Context(), InstanceGroupManager{Name: "g", Zone: "z1", TargetSize: 1}); err != nil {
		t.Fatal(err)
	}

	edits := 0

	err := m.UpdateInstanceGroupManagerGCP(t.Context(), "", "z1", "g", func(igm InstanceGroupManager) (InstanceGroupManager, error) {
		igm.BaseInstanceName = "vm"

		if edits++; edits > 1 {
			return igm, nil
		}

		return igm, m.ResizeInstanceGroupManagerGCP(t.Context(), "", "z1", "g", 5)
	})
	if err != nil {
		t.Fatal(err)
	}

	if g, _ := m.GetInstanceGroupManagerGCP("", "z1", "g"); g.TargetSize != 5 || g.BaseInstanceName != "vm" {
		t.Fatalf("targetSize %d baseInstanceName %q, want the resize to 5 and the new name", g.TargetSize, g.BaseInstanceName)
	}
}
