package servicenetworking

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

const (
	testService  = "services/servicenetworking.googleapis.com"
	otherService = "services/other.googleapis.com"
)

// TestServiceNetworkingSnapshot checks that connections survive a snapshot
// restored into a fresh backend, each under its own service.
func TestServiceNetworkingSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New()

	const network = "projects/p/global/networks/a"

	for _, service := range []string{testService, otherService} {
		if _, err := src.Connect(service, network, []string{"r1"}); err != nil {
			t.Fatalf("connect %s: %v", service, err)
		}
	}

	data, err := src.Snapshot(ctx, false)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := New()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	want := []Connection{
		{Network: network, Peering: PeeringName, ReservedPeeringRanges: []string{"r1"}, Service: otherService},
		{Network: network, Peering: PeeringName, ReservedPeeringRanges: []string{"r1"}, Service: testService},
	}
	if got := dst.List(AllServices, network); !reflect.DeepEqual(got, want) {
		t.Fatalf("after restore = %+v, want %+v", got, want)
	}

	if err := dst.Disconnect(testService, PeeringName, network); err != nil {
		t.Fatalf("disconnect: %v", err)
	}

	if got := dst.List(AllServices, AllNetworks); !reflect.DeepEqual(got, want[:1]) {
		t.Fatalf("after disconnect = %+v, want %+v", got, want[:1])
	}
}

// TestRestoreEarlierSnapshot reads a snapshot that keeps the client's
// documents under the network alone, some of them not a connection.
func TestRestoreEarlierSnapshot(t *testing.T) {
	const a, b = "projects/p/global/networks/a", "projects/p/global/networks/b"

	data := json.RawMessage(`{"connections":{
		"` + a + `":{"network":"` + a + `","reservedPeeringRanges":["r1"],"service":"` + testService + `","peering":"spoofed"},
		"` + b + `":{"reservedPeeringRanges":["r2"],"service":"` + testService + `","peering":"` + PeeringName + `"},
		"-":["not","an","object"]}}`)

	m := New()
	if err := m.Restore(context.Background(), data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	want := []Connection{
		{Network: a, Peering: PeeringName, ReservedPeeringRanges: []string{"r1"}, Service: testService},
		{Network: b, Peering: PeeringName, ReservedPeeringRanges: []string{"r2"}, Service: testService},
	}
	if got := m.List(testService, AllNetworks); !reflect.DeepEqual(got, want) {
		t.Fatalf("after restore = %+v, want %+v", got, want)
	}
}

// TestReadsAreCopies: changing a result does not change the stored connection.
func TestReadsAreCopies(t *testing.T) {
	m := New()
	ranges := []string{"r1"}

	conn, err := m.Connect(testService, "projects/p/global/networks/a", ranges)
	if err != nil {
		t.Fatal(err)
	}

	ranges[0] = "changed"
	conn.ReservedPeeringRanges[0] = "changed"
	m.List(testService, AllNetworks)[0].ReservedPeeringRanges[0] = "changed"

	if got := m.List(testService, AllNetworks)[0].ReservedPeeringRanges[0]; got != "r1" {
		t.Fatalf("stored range = %q, want r1", got)
	}
}
