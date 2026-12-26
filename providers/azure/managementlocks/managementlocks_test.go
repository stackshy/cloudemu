package managementlocks

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func put(t *testing.T, m *Mock, lockScope, name, level string) {
	t.Helper()

	if _, _, err := m.CreateOrUpdateLock(t.Context(), driver.Lock{Scope: lockScope, Name: name, Level: level}); err != nil {
		t.Fatal(err)
	}
}

// TestMoveTree moves the locks of a resource and its children onto the new id
// and leaves a sibling's and the group's locks alone.
func TestMoveTree(t *testing.T) {
	m := New()
	put(t, m, "/subscriptions/s/resourceGroups/rg1/providers/P/t/a", "l1", "CanNotDelete")
	put(t, m, "/subscriptions/s/resourceGroups/rg1/providers/P/t/a/c/x", "l2", "ReadOnly")
	put(t, m, "/subscriptions/s/resourceGroups/rg1/providers/P/t/ab", "l3", "ReadOnly")
	put(t, m, "/subscriptions/s/resourceGroups/rg1", "l4", "CanNotDelete")

	m.MoveTree(scope.Move{
		ResourceID: "/subscriptions/s/resourceGroups/rg1/providers/P/t/a",
		OldRoot:    "/subscriptions/s/resourceGroups/rg1",
		NewRoot:    "/subscriptions/s/resourceGroups/rg2",
	})

	if _, err := m.GetLock(t.Context(), "/subscriptions/s/resourceGroups/rg2/providers/P/t/a", "l1"); err != nil {
		t.Error("lock l1 did not move")
	}

	if _, err := m.GetLock(t.Context(), "/subscriptions/s/resourceGroups/rg2/providers/P/t/a/c/x", "l2"); err != nil {
		t.Error("child lock l2 did not move")
	}

	if _, err := m.GetLock(t.Context(), "/subscriptions/s/resourceGroups/rg1/providers/P/t/a", "l1"); err == nil {
		t.Error("lock l1 left at the old id")
	}

	if _, err := m.GetLock(t.Context(), "/subscriptions/s/resourceGroups/rg1/providers/P/t/ab", "l3"); err != nil {
		t.Error("prefix sibling lock l3 moved")
	}

	if _, err := m.GetLock(t.Context(), "/subscriptions/s/resourceGroups/rg1", "l4"); err != nil {
		t.Error("group lock l4 moved")
	}
}
