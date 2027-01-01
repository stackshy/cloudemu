package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// savedRegistry is a registrySnapshot with typed records.
type savedRegistry struct {
	Operations []opdriver.Operation `json:"operations,omitempty"`
	Seq        uint64               `json:"seq,omitempty"`
}

func state(t testing.TB, m *Mock) string {
	t.Helper()

	seg, err := snapshottest.Take(context.Background(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	return string(seg.State)
}

func wantState(t *testing.T, m *Mock) {
	t.Helper()

	ops, err := m.ListOperations(context.Background(), "projects", opdriver.Filter{ParentPrefix: true})
	requireNoError(t, err)

	// A snapshot retains the result, skipping the simulated wait.
	for i := range ops {
		ops[i].Done = true
	}

	want, err := json.Marshal(savedRegistry{Operations: ops, Seq: m.seq})
	requireNoError(t, err)
	assertEqual(t, state(t, m), string(want))
}

func TestSnapshotSettlesPendingOperation(t *testing.T) {
	ctx, clock := t.Context(), testClock()
	m := New(clock, Limits{})
	start := fullStart()
	start.RequestID = "11111111-1111-4111-8111-111111111111"
	start.PendingUntil = clock.Now().Add(time.Minute)

	pending, err := m.Record(start)
	requireNoError(t, err)
	assertEqual(t, pending.Done, false)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	first, err := m.FirstOperation(ctx, start.RequestID, start.Type, start.Target)
	requireNoError(t, err)
	assertEqual(t, *first, pending)

	restored := New(clock, Limits{})
	requireNoError(t, restored.Restore(ctx, seg))

	done, err := restored.CancelOperation(ctx, start.Name)
	requireNoError(t, err)
	pending.Done = true
	assertEqual(t, *done, pending)

	clock.Advance(time.Minute)
	settled, err := m.GetOperation(ctx, start.Name)
	requireNoError(t, err)
	assertEqual(t, settled, done)
}

// TestSnapshotBytes: the saved state is what json.Marshal writes for the
// records, before and after a cancel, a delete and a restore.
func TestSnapshotBytes(t *testing.T) {
	ctx := context.Background()
	m := New(testClock(), Limits{})
	assertEqual(t, state(t, m), "{}")

	full := fullStart()
	full.Target, full.Result = "a <b> & c", json.RawMessage(`{ "name": "<v>" }`)
	full.PendingUntil = m.clock.Now().Add(time.Minute)

	_, err := m.Record(full)
	requireNoError(t, err)

	record(t, m, "projects/other", "x")
	last := record(t, m, testParent, "last")
	wantState(t, m)

	_, err = m.CancelOperation(ctx, full.Name)
	requireNoError(t, err)
	requireNoError(t, m.DeleteOperation(ctx, last.Name))
	wantState(t, m)

	restored := New(testClock(), Limits{})
	requireNoError(t, restored.Restore(ctx, snapshot.Segment{State: json.RawMessage(state(t, m))}))
	assertEqual(t, state(t, restored), state(t, m))
	record(t, restored, testParent, "next")
	wantState(t, restored)
}

// TestRestoreIgnoresFormatting: a state someone formatted for reading loads,
// members this build does not know included, and is saved without the space.
func TestRestoreIgnoresFormatting(t *testing.T) {
	m := New(testClock(), Limits{})
	saved := ` { "extra" : [ 1 ], "operations": [ {"name": "projects/a", "kind": "lro", "parent": "projects/p"} ], "seq": 4 } `

	requireNoError(t, m.Restore(context.Background(), snapshot.Segment{State: json.RawMessage(saved)}))
	assertEqual(t, state(t, m), `{"operations":[{"name":"projects/a","kind":"lro","parent":"projects/p"}],"seq":4}`)

	for _, bad := range []string{``, `[]`, `{"operations":{}}`, `{"operations":[1]}`, `{"operations":[{"seq":"x"}]}`, `{"seq":-1}`} {
		if err := m.Restore(context.Background(), snapshot.Segment{State: json.RawMessage(bad)}); err == nil {
			t.Errorf("Restore of %q succeeded", bad)
		}
	}
}

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	ctx := context.Background()
	m := New(testClock(), Limits{PerParent: 2})
	first := record(t, m, testParent, "a")
	second := record(t, m, testParent, "b")

	requireNoError(t, snapshottest.Isolated(ctx, m, func() error {
		if _, err := m.CancelOperation(ctx, first.Name); err != nil {
			return err
		}

		record(t, m, testParent, "c")

		return m.DeleteOperation(ctx, second.Name)
	}))
}

// TestSnapshotEncodesRecordsOnce: the cost of a snapshot does not grow with the
// fields of its records, which were encoded when they were made.
func TestSnapshotEncodesRecordsOnce(t *testing.T) {
	const most = 60

	m := New(testClock(), Limits{})
	fill(t, m, 1000)

	restored := New(testClock(), Limits{})
	requireNoError(t, restored.Restore(context.Background(), snapshot.Segment{State: json.RawMessage(state(t, m))}))

	for name, m := range map[string]*Mock{"recorded": m, "restored": restored} {
		if n := testing.AllocsPerRun(10, func() { state(t, m) }); n > most {
			t.Errorf("a snapshot of 1000 %s operations allocates %.0f times, want at most %d", name, n, most)
		}
	}
}

func fill(t testing.TB, m *Mock, n int) {
	t.Helper()

	for i := range n {
		s := fullStart()
		s.Name = fmt.Sprintf("%s/operations/%d", testParent, i)

		if _, err := m.Record(s); err != nil {
			t.Fatal(err)
		}
	}
}

// benchmarkRecords is the Azure cap.
const benchmarkRecords = 50_000

func BenchmarkSnapshot(b *testing.B) {
	m := New(testClock(), Limits{})
	fill(b, m, benchmarkRecords)

	for b.Loop() {
		state(b, m)
	}
}

func BenchmarkRestore(b *testing.B) {
	m := New(testClock(), Limits{})
	fill(b, m, benchmarkRecords)

	seg := snapshot.Segment{State: json.RawMessage(state(b, m))}

	for b.Loop() {
		if err := m.Restore(b.Context(), seg); err != nil {
			b.Fatal(err)
		}
	}
}
