package managementlocks

import "testing"

// TestMoveTree moves the locks of a resource and its children onto the new id
// and leaves a sibling's and the group's locks alone.
func TestMoveTree(t *testing.T) {
	m := New()
	m.Put("/subscriptions/s/resourceGroups/rg1/providers/P/t/a", "l1", "CanNotDelete", "")
	m.Put("/subscriptions/s/resourceGroups/rg1/providers/P/t/a/c/x", "l2", "ReadOnly", "")
	m.Put("/subscriptions/s/resourceGroups/rg1/providers/P/t/ab", "l3", "ReadOnly", "")
	m.Put("/subscriptions/s/resourceGroups/rg1", "l4", "CanNotDelete", "")

	m.MoveTree("/subscriptions/s/resourceGroups/rg1/providers/P/t/a", "/subscriptions/s/resourceGroups/rg2/providers/P/t/a")

	if _, ok := m.Get("/subscriptions/s/resourceGroups/rg2/providers/P/t/a", "l1"); !ok {
		t.Error("lock l1 did not move")
	}

	if _, ok := m.Get("/subscriptions/s/resourceGroups/rg2/providers/P/t/a/c/x", "l2"); !ok {
		t.Error("child lock l2 did not move")
	}

	if _, ok := m.Get("/subscriptions/s/resourceGroups/rg1/providers/P/t/a", "l1"); ok {
		t.Error("lock l1 left at the old id")
	}

	if _, ok := m.Get("/subscriptions/s/resourceGroups/rg1/providers/P/t/ab", "l3"); !ok {
		t.Error("prefix sibling lock l3 moved")
	}

	if _, ok := m.Get("/subscriptions/s/resourceGroups/rg1", "l4"); !ok {
		t.Error("group lock l4 moved")
	}
}
