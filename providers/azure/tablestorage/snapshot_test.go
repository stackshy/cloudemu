package tablestorage

import (
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

// restored returns a mock on clk that holds the snapshotted state of src.
func restored(t *testing.T, src *Mock, clk config.Clock) *Mock {
	t.Helper()

	seg, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := New(config.NewOptions(config.WithClock(clk)))
	if err := dst.Restore(t.Context(), seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	return dst
}

func mustGet(t *testing.T, m *Mock, table, pk, rk string) driver.Entity {
	t.Helper()

	e, err := m.GetEntity(t.Context(), table, pk, rk)
	if err != nil {
		t.Fatalf("GetEntity %s/%s: %v", pk, rk, err)
	}

	return e
}

// TestTableStorageSnapshotKeepsTablesAndEntities: tables, an empty one
// included, and entities read back the same, with every property type, etag and
// Timestamp.
func TestTableStorageSnapshotKeepsTablesAndEntities(t *testing.T) {
	src := newMock(t)

	for _, name := range []string{"people", "empty"} {
		if err := src.CreateTable(t.Context(), name); err != nil {
			t.Fatalf("CreateTable %s: %v", name, err)
		}
	}

	seed(t, src, "people", "org", "alice", driver.Entity{
		"Name": "Alice", "Active": true, "Score": 1.5, "Note": nil,
		"Big": "9007199254740993", "Big@odata.type": edmInt64, // beyond 2^53
		"Int": 7, "Int32": int32(8), "Joined": time.Date(2024, 2, 3, 4, 5, 6, 7, time.UTC), "Photo": []byte{0, 1, 255},
	})
	seed(t, src, "people", "org", "bob", driver.Entity{"Big": "1", "Big@odata.type": edmInt64})

	want := mustGet(t, src, "people", "org", "alice")
	dst := restored(t, src, config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)))

	if got := mustGet(t, dst, "people", "org", "alice"); !reflect.DeepEqual(got, want) {
		t.Errorf("entity after restore = %#v, want %#v", got, want)
	}

	names, err := dst.ListTables(t.Context())
	if err != nil || !reflect.DeepEqual(names, []string{"empty", "people"}) {
		t.Errorf("ListTables = %v, %v; want empty and people", names, err)
	}

	if got := queryRowKeys(t, dst, "people", "Big gt 1L"); !sameSet(got, []string{"alice"}) {
		t.Errorf("Int64 filter after restore = %v, want alice", got)
	}

	// The restored etag still guards a conditional update.
	etag, _ := want[etagProp].(string)
	upd := driver.Entity{"PartitionKey": "org", "RowKey": "alice", "Name": "Al"}

	_, err = dst.UpdateEntity(t.Context(), "people", "org", "alice", upd, driver.UpdateModeMerge, "W/\"stale\"")
	if cerrors.GetCode(err) != cerrors.Aborted {
		t.Errorf("update with a stale etag = %v, want Aborted", err)
	}

	if _, err := dst.UpdateEntity(t.Context(), "people", "org", "alice", upd, driver.UpdateModeMerge, etag); err != nil {
		t.Errorf("update with the restored etag: %v", err)
	}

	if got := mustGet(t, src, "people", "org", "alice"); !reflect.DeepEqual(got, want) {
		t.Errorf("a write to the restored mock changed the source: %#v", got)
	}
}

// TestTableStorageSnapshotKeepsLastTS: a write after a restore gets a later
// Timestamp and another etag than every earlier write, even when the clock of
// the restored mock stands still or is behind.
func TestTableStorageSnapshotKeepsLastTS(t *testing.T) {
	src := newMock(t)
	if err := src.CreateTable(t.Context(), "tbl"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, src, "tbl", "p", "kept", nil)
	seed(t, src, "tbl", "p", "deleted", nil)

	last := mustGet(t, src, "tbl", "p", "deleted")
	if err := src.DeleteEntity(t.Context(), "tbl", "p", "deleted", driver.MatchAny); err != nil {
		t.Fatalf("DeleteEntity: %v", err)
	}

	dst := restored(t, src, config.NewFakeClock(time.Date(2024, 12, 31, 0, 0, 0, 0, time.UTC)))
	seed(t, dst, "tbl", "p", "new", nil)

	got := mustGet(t, dst, "tbl", "p", "new")

	if !timestampOf(t, got).After(timestampOf(t, last)) {
		t.Errorf("Timestamp after restore = %v, want later than %v", got[timestampProp], last[timestampProp])
	}

	if got[etagProp] == last[etagProp] {
		t.Errorf("etag %v was handed out twice", got[etagProp])
	}
}

func timestampOf(t *testing.T, e driver.Entity) time.Time {
	t.Helper()

	s, _ := e[timestampProp].(string)

	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("Timestamp %q: %v", s, err)
	}

	return ts
}

// TestTableStorageRestoreRejectsBadState: state that is not a Table Storage
// snapshot is an error, not a mock with half of the tables.
func TestTableStorageRestoreRejectsBadState(t *testing.T) {
	for name, state := range map[string]string{
		"not json":     `{`,
		"bad property": `{"tables":{"tbl":{"entities":{"k":{"properties":{"n":"x"},"types":{"n":"int64"}}}}}}`,
	} {
		m := newMock(t)
		if err := m.CreateTable(t.Context(), "before"); err != nil {
			t.Fatalf("CreateTable: %v", err)
		}

		if err := m.Restore(t.Context(), snapshot.Segment{State: []byte(state)}); err == nil {
			t.Errorf("%s: Restore accepted it", name)
		}

		if names, _ := m.ListTables(t.Context()); !reflect.DeepEqual(names, []string{"before"}) {
			t.Errorf("%s: tables = %v, want the ones from before", name, names)
		}
	}
}

// TestTableStorageSnapshotDuringWrites takes snapshots while entities change.
func TestTableStorageSnapshotDuringWrites(t *testing.T) {
	src := newMock(t)
	if err := src.CreateTable(t.Context(), "tbl"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, src, "tbl", "p", "r", nil)

	done := make(chan error, 1)

	go func() {
		for n := range 200 {
			e := driver.Entity{"PartitionKey": "p", "RowKey": "r", "N": n}
			if _, err := src.UpdateEntity(t.Context(), "tbl", "p", "r", e, driver.UpdateModeMerge, ""); err != nil {
				done <- err
				return
			}
		}

		done <- nil
	}()

	for range 20 {
		restored(t, src, config.RealClock{})
	}

	if err := <-done; err != nil {
		t.Fatalf("UpdateEntity: %v", err)
	}
}
