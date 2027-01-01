package armoverlay

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestOverlayMoveTree re-keys an entry and its children onto the new id and
// leaves a sibling that only shares a name prefix alone.
func TestOverlayMoveTree(t *testing.T) {
	m := New(nil)
	m.Capture("/subscriptions/s/resourceGroups/rg1/providers/P/t/a", map[string]any{"k": "a"})
	m.Capture("/subscriptions/s/resourceGroups/rg1/providers/P/t/a/c/x", map[string]any{"k": "child"})
	m.Capture("/subscriptions/s/resourceGroups/rg1/providers/P/t/ab", map[string]any{"k": "ab"})

	// The request spells the resource in another casing; keys keep their own.
	if err := m.MoveTree(t.Context(), scope.Move{
		ResourceID: "/subscriptions/s/resourceGroups/rg1/providers/p/T/A",
		OldRoot:    "/subscriptions/s/resourceGroups/rg1",
		NewRoot:    "/subscriptions/s2/resourceGroups/rg2",
	}); err != nil {
		t.Fatal(err)
	}

	if got := m.Lookup("/subscriptions/s2/resourceGroups/rg2/providers/P/t/a"); got["k"] != "a" {
		t.Errorf("moved entry = %v", got)
	}

	if got := m.Lookup("/subscriptions/s2/resourceGroups/rg2/providers/P/t/a/c/x"); got["k"] != "child" {
		t.Errorf("moved child = %v", got)
	}

	if got := m.Lookup("/subscriptions/s/resourceGroups/rg1/providers/P/t/a"); got != nil {
		t.Errorf("old entry left behind: %v", got)
	}

	if got := m.Lookup("/subscriptions/s/resourceGroups/rg1/providers/P/t/ab"); got["k"] != "ab" {
		t.Errorf("prefix sibling moved: %v", got)
	}
}
