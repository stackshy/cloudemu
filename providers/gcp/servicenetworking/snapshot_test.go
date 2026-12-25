package servicenetworking

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestServiceNetworkingSnapshot checks that connections survive a snapshot
// restored into a fresh backend, with their filled-in output fields.
func TestServiceNetworkingSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New()

	const network = "projects/p/global/networks/a"

	stored := src.Connect("servicenetworking.googleapis.com", network,
		json.RawMessage(`{"network":"`+network+`","reservedPeeringRanges":["r1"]}`))

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := New()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got := dst.List(network)
	if len(got) != 1 || string(got[0]) != string(stored) {
		t.Fatalf("after restore = %s, want [%s]", got, stored)
	}

	var c struct{ Service, Peering string }
	if err := json.Unmarshal(got[0], &c); err != nil {
		t.Fatal(err)
	}

	if c.Service != "services/servicenetworking.googleapis.com" || c.Peering != PeeringName {
		t.Fatalf("restored connection = %+v, want service and peering", c)
	}

	dst.Disconnect(network)

	if n := len(dst.List(AllNetworks)); n != 0 {
		t.Fatalf("got %d connections after disconnect, want 0", n)
	}
}
