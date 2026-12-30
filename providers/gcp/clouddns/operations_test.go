package clouddns

import (
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// restored returns a new mock on the snapshots of src and of its operations.
func restored(t *testing.T, src *Mock) *Mock {
	t.Helper()

	dst := newTestMock()

	for _, p := range []struct{ from, to snapshot.Snapshottable }{
		{src, dst}, {src.ops.(*operations.Mock), dst.ops.(*operations.Mock)},
	} {
		seg, err := snapshottest.Take(t.Context(), p.from, snapshot.Options{})
		if err != nil {
			t.Fatal(err)
		}

		if err := p.to.Restore(t.Context(), seg); err != nil {
			t.Fatal(err)
		}
	}

	return dst
}

// TestCloudDNSChangeIDAfterRestore: neither a change nor a zone operation made
// after a restore gets an id from before it.
func TestCloudDNSChangeIDAfterRestore(t *testing.T) {
	ctx := t.Context()
	src := newTestMock()

	zone, err := src.CreateZone(ctx, driver.ZoneConfig{Name: "z"})
	if err != nil {
		t.Fatal(err)
	}

	// act makes one change and one zone operation and returns their ids.
	act := func(m *Mock) (change *driver.GCPChange, op *driver.ZoneOperation) {
		t.Helper()

		change, err := m.AppendChange(ctx, zone.ID, &driver.GCPChange{})
		if err != nil {
			t.Fatal(err)
		}

		op, err = m.RecordZoneOperation(ctx, zone.ID, &driver.ZoneOperation{Type: "update", User: "u", OldZone: zone, NewZone: zone})
		if err != nil {
			t.Fatal(err)
		}

		return change, op
	}

	changes, ops := map[string]bool{}, map[string]bool{}

	var last *driver.ZoneOperation

	for range 2 {
		var change *driver.GCPChange

		change, last = act(src)
		changes[change.ID], ops[last.ID] = true, true
	}

	dst := restored(t, src)

	if got, err := dst.GetZoneOperation(ctx, zone.ID, last.ID); err != nil || !reflect.DeepEqual(got, last) {
		t.Errorf("GetZoneOperation after restore = %+v, %v; want %+v", got, err, last)
	}

	if change, op := act(dst); changes[change.ID] || ops[op.ID] {
		t.Errorf("ids after restore: change %s of %v, operation %s of %v; want new ones", change.ID, changes, op.ID, ops)
	}
}

// TestZoneOperationIDsPastCap: the store drops a zone's oldest operations, and
// the next id still follows the newest one.
func TestZoneOperationIDsPastCap(t *testing.T) {
	const limit = 3

	ctx := t.Context()
	base := newTestMock()
	m := New(base.opts, operations.New(base.opts.Clock, operations.Limits{PerParent: limit}))

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z"})
	if err != nil {
		t.Fatal(err)
	}

	for range limit + 2 {
		if _, err := m.RecordZoneOperation(ctx, zone.ID, &driver.ZoneOperation{Type: "update"}); err != nil {
			t.Fatal(err)
		}
	}

	ops, err := m.ListZoneOperations(ctx, zone.ID)
	if err != nil || len(ops) != limit || ops[0].ID != "3" || ops[limit-1].ID != "5" {
		t.Errorf("ListZoneOperations = %+v, %v; want ids 3 to 5", ops, err)
	}
}

// TestLogTimesFromClock: the provider's clock stamps changes and operations.
func TestLogTimesFromClock(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	want := m.opts.Clock.Now().UTC().Format(time.RFC3339)

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z"})
	if err != nil {
		t.Fatal(err)
	}

	change, err := m.AppendChange(ctx, zone.ID, &driver.GCPChange{})
	if err != nil || change.StartTime != want {
		t.Errorf("change = %+v, %v; want start time %s", change, err, want)
	}

	op, err := m.RecordZoneOperation(ctx, zone.ID, &driver.ZoneOperation{Type: "insert"})
	if err != nil || op.StartTime != want {
		t.Errorf("operation = %+v, %v; want start time %s", op, err, want)
	}
}

// TestZoneOperationIDsConcurrent: operations logged at the same time each get
// their own id.
func TestZoneOperationIDsConcurrent(t *testing.T) {
	const callers = 16

	ctx := t.Context()
	m := newTestMock()

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z"})
	if err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, callers)

	for range callers {
		go func() {
			_, err := m.RecordZoneOperation(ctx, zone.ID, &driver.ZoneOperation{Type: "update"})
			errs <- err
		}()
	}

	for range callers {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}

	if ops, err := m.ListZoneOperations(ctx, zone.ID); err != nil || len(ops) != callers {
		t.Errorf("%d operations, %v; want %d", len(ops), err, callers)
	}
}

func TestZoneDNSNameAfterRestore(t *testing.T) {
	m := newTestMock()

	z, err := m.CreateZone(t.Context(), driver.ZoneConfig{Name: "z", DNSName: "ex.com."})
	if err != nil {
		t.Fatal(err)
	}

	if got, err := restored(t, m).GetZone(t.Context(), z.ID); err != nil || got.DNSName != "ex.com." {
		t.Fatalf("restored zone = %+v, %v; want ex.com.", got, err)
	}
}
