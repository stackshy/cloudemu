package tagsatscope

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestMoveTree re-keys a scope and its children onto the new id and leaves a
// sibling that only shares a name prefix alone.
func TestMoveTree(t *testing.T) {
	m := New()
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/a", map[string]string{"k": "a"})
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/a/c/x", map[string]string{"k": "child"})
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/ab", map[string]string{"k": "ab"})

	m.MoveTree(scope.Move{
		ResourceID: "/subscriptions/s/resourceGroups/RG1/providers/P/t/A",
		OldRoot:    "/subscriptions/s/resourceGroups/RG1",
		NewRoot:    "/subscriptions/s/resourceGroups/rg2",
	})

	if got := m.Get("subscriptions/s/resourceGroups/rg2/providers/P/t/a"); got["k"] != "a" {
		t.Errorf("moved scope = %v", got)
	}

	if got := m.Get("subscriptions/s/resourceGroups/rg2/providers/P/t/a/c/x"); got["k"] != "child" {
		t.Errorf("moved child = %v", got)
	}

	if got := m.Get("subscriptions/s/resourceGroups/rg1/providers/P/t/a"); len(got) != 0 {
		t.Errorf("old scope left behind: %v", got)
	}

	if got := m.Get("subscriptions/s/resourceGroups/rg1/providers/P/t/ab"); got["k"] != "ab" {
		t.Errorf("prefix sibling moved: %v", got)
	}
}
