package armoverlay

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func TestOverlayCaptureLookupEvict(t *testing.T) {
	m := New(nil)

	const (
		rg1   = "/subscriptions/s/resourceGroups/rg1"
		rg10  = "/subscriptions/s/resourceGroups/rg10"
		vnet1 = rg1 + "/providers/Microsoft.Network/virtualNetworks/v1"
	)

	m.Capture(vnet1, map[string]any{"p": map[string]any{"k": "v"}})
	m.Capture(rg10+"/providers/Microsoft.Network/virtualNetworks/v2", map[string]any{"p": "x"})

	got := m.Lookup(vnet1)
	got["p"].(map[string]any)["k"] = "mutated"

	if v := m.Lookup(vnet1)["p"].(map[string]any)["k"]; v != "v" {
		t.Fatalf("stored value = %v, want v (Lookup must return a copy)", v)
	}

	if err := m.PurgeTree(t.Context(), "/subscriptions/s/resourcegroups/RG1/"); err != nil {
		t.Fatal(err)
	}

	if m.Lookup(vnet1) != nil {
		t.Error("PurgeTree left an entry under the deleted group")
	}

	if m.Lookup(rg10+"/providers/Microsoft.Network/virtualNetworks/v2") == nil {
		t.Error("PurgeTree of rg1 removed an entry under rg10")
	}

	m.Capture(rg10, map[string]any{"a": 1.0})
	m.Capture(rg10, nil)

	if m.Lookup(rg10) != nil {
		t.Error("an empty Capture did not clear the entry")
	}
}

func TestOverlaySnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := New(nil)
	src.Capture("/subscriptions/s/resourceGroups/rg/x", map[string]any{"policy": "Disabled"})

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(nil)
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if got := dst.Lookup("/subscriptions/s/resourceGroups/rg/x"); got["policy"] != "Disabled" {
		t.Fatalf("restored entry = %v", got)
	}
}
