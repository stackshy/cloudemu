package filestore

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func newTestMock(t *testing.T) *Mock {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(clock)))
}

func testInstance() *Instance {
	return &Instance{
		Tier: "BASIC_HDD", Labels: map[string]string{"env": "rt"},
		FileShares: []FileShare{{Name: "share1", CapacityGb: 1024, NFSExportOptions: []NFSExport{{
			IPRanges: []string{"10.0.0.0/24"}, AccessMode: DefaultAccessMode, SquashMode: DefaultSquashMode,
		}}}},
		Networks: []Network{{Network: "default", Modes: []string{DefaultAddressMode}, ConnectMode: DefaultConnectMode}},
	}
}

// TestFilestoreSnapshot checks that an instance and the address counter
// survive a snapshot restored into a fresh backend.
func TestFilestoreSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newTestMock(t)

	const name = "projects/p/locations/us-central1/instances/a"

	created, err := src.Create(name, testInstance())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newTestMock(t)
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.Get(name)
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if !reflect.DeepEqual(got, created) {
		t.Fatalf("after restore = %+v, want %+v", got, created)
	}

	if !dst.Owns(name) || !dst.OwnsAnyIn("p", "us-central1") {
		t.Fatal("restored backend does not own the instance")
	}

	next, err := dst.Create("projects/p/locations/us-central1/instances/b", testInstance())
	if err != nil {
		t.Fatalf("create after restore: %v", err)
	}

	if a, b := created.Networks[0].IPAddresses[0], next.Networks[0].IPAddresses[0]; a == b {
		t.Fatalf("address %s handed out twice: the counter was not restored", a)
	}
}

// TestFilestoreCopies checks that a caller cannot change stored state
// through a returned or passed-in instance.
func TestFilestoreCopies(t *testing.T) {
	m := newTestMock(t)

	const name = "projects/p/locations/l/instances/a"

	in := testInstance()

	got, err := m.Create(name, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	in.Labels["env"] = "changed"
	got.FileShares[0].NFSExportOptions[0].IPRanges[0] = "changed"

	again, err := m.Get(name)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if again.Labels["env"] != "rt" || again.FileShares[0].NFSExportOptions[0].IPRanges[0] != "10.0.0.0/24" {
		t.Fatalf("stored instance changed through a copy: %+v", again)
	}
}
