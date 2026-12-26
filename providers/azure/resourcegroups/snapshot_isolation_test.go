package resourcegroups

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := New(nil)
	ctx := t.Context()

	m.Put("sub", "rg", map[string]any{"tags": map[string]any{"env": "before"}})

	err := snapshottest.Isolated(ctx, m, func() error {
		m.Put("sub", "rg", map[string]any{"tags": map[string]any{"env": "after"}})
		m.Put("sub", "other", map[string]any{})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
