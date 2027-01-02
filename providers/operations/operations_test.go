package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const testParent = "projects/p/locations/l"

func testClock() *config.FakeClock {
	return config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertNotFound(t *testing.T, err error) {
	t.Helper()

	if !cerrors.IsNotFound(err) {
		t.Errorf("err = %v, want NotFound", err)
	}
}

func assertEqual(t *testing.T, got, want any) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func record(t *testing.T, m *Mock, parent, id string) opdriver.Operation {
	t.Helper()

	op, err := m.Record(opdriver.Start{Name: parent + "/operations/" + id, Kind: opdriver.KindLRO, Service: "run", Parent: parent})
	requireNoError(t, err)

	return op
}

// ids lists the last name segments under parent, in list order.
func ids(t *testing.T, m *Mock, parent string, f opdriver.Filter) string {
	t.Helper()

	ops, err := m.ListOperations(context.Background(), parent, f)
	requireNoError(t, err)

	out := make([]string, 0, len(ops))
	for i := range ops {
		out = append(out, ops[i].Name[strings.LastIndex(ops[i].Name, "/")+1:])
	}

	return strings.Join(out, " ")
}

func fullStart() opdriver.Start {
	return opdriver.Start{
		Name: testParent + "/operations/op-1", Kind: opdriver.KindWorkRequest, Service: "vcn", Parent: testParent,
		Type: "CREATE_VCN", Target: "ocid1.vcn", TargetID: "7", ResultPath: "/result", Progress: 60,
		Err:       &opdriver.Error{Code: cerrors.FailedPrecondition, Reason: "InUse", Message: "in use"},
		Resources: []opdriver.Resource{{Type: "vcn", ID: "ocid1.vcn", Action: "CREATED", URL: "/vcns/1"}},
		Result:    json.RawMessage(`{"name":"v"}`),
		Detail:    json.RawMessage(`{"verb":"create"}`),
	}
}

func TestRecordAndGetOperation(t *testing.T) {
	ctx, clock := context.Background(), testClock()
	m := New(clock, Limits{})
	start := fullStart()

	recorded, err := m.Record(start)
	requireNoError(t, err)

	now := clock.Now()
	clock.Advance(time.Hour)

	got, err := m.GetOperation(ctx, start.Name)
	requireNoError(t, err)
	assertEqual(t, *got, recorded)
	assertEqual(t, *got, opdriver.Operation{
		Name: start.Name, Kind: start.Kind, Service: start.Service, Parent: start.Parent, Type: start.Type,
		Target: start.Target, TargetID: start.TargetID, ResultPath: start.ResultPath, Done: true, Err: start.Err,
		Progress: 60, Resources: start.Resources, Result: start.Result, Detail: start.Detail,
		Seq: 1, Created: now, Started: now, Ended: now,
	})

	if op := record(t, m, testParent, "op-2"); op.Progress != 100 || !op.Created.Equal(clock.Now()) {
		t.Errorf("Progress = %d, Created = %v, want 100 and the clock's time", op.Progress, op.Created)
	}

	_, err = m.GetOperation(ctx, "nope")
	assertNotFound(t, err)
}

func TestRecordRejectsBadStart(t *testing.T) {
	m := New(testClock(), Limits{})

	for _, s := range []opdriver.Start{{Kind: opdriver.KindLRO}, {Name: "op"}, {Name: "op", Kind: "poll"}} {
		if _, err := m.Record(s); !cerrors.IsInvalidArgument(err) {
			t.Errorf("Record(%+v) = %v, want InvalidArgument", s, err)
		}
	}

	assertEqual(t, ids(t, m, "", opdriver.Filter{}), "")
}

func TestListOperationsScopeAndOrder(t *testing.T) {
	m := New(testClock(), Limits{})

	record(t, m, "projects/p/zones/z", "c")
	record(t, m, "projects/p2/zones/z", "x")
	record(t, m, "projects/p/global", "b")
	record(t, m, "projects/p/zones/z", "a")

	for _, tc := range []struct {
		parent string
		prefix bool
		want   string
	}{
		{"projects/p/zones/z", false, "c a"},
		{"projects/p", false, ""},
		{"projects/p", true, "c b a"},
		{"projects/p/zones/z", true, "c a"},
		{"projects/p2", true, "x"},
	} {
		assertEqual(t, ids(t, m, tc.parent, opdriver.Filter{ParentPrefix: tc.prefix}), tc.want)
	}
}

func TestListOperationsFilter(t *testing.T) {
	m := New(testClock(), Limits{})

	for i, s := range []opdriver.Start{
		{Kind: opdriver.KindLRO, Service: "run", Type: "create", Target: "s1"},
		{Kind: opdriver.KindLRO, Service: "run", Type: "delete", Target: "s1"},
		{Kind: opdriver.KindCompute, Service: "compute", Type: "create", Target: "vm"},
	} {
		s.Name, s.Parent = fmt.Sprintf("operations/%d", i), testParent
		_, err := m.Record(s)
		requireNoError(t, err)
	}

	for _, tc := range []struct {
		f    opdriver.Filter
		want string
	}{
		{opdriver.Filter{}, "0 1 2"},
		{opdriver.Filter{Service: "run"}, "0 1"},
		{opdriver.Filter{Type: "create"}, "0 2"},
		{opdriver.Filter{Target: "vm"}, "2"},
		{opdriver.Filter{Kind: opdriver.KindCompute}, "2"},
		{opdriver.Filter{Service: "run", Type: "delete"}, "1"},
		{opdriver.Filter{Service: "redis"}, ""},
	} {
		assertEqual(t, ids(t, m, testParent, tc.f), tc.want)
	}

	_, err := m.Record(opdriver.Start{
		Name: "operations/3", Parent: testParent, Kind: opdriver.KindLRO, Err: &opdriver.Error{Message: "boom"},
	})
	requireNoError(t, err)
	assertEqual(t, ids(t, m, testParent, opdriver.Filter{OmitSucceeded: true}), "3")
}

func TestFirstOperationOfARequest(t *testing.T) {
	ctx, m := context.Background(), New(testClock(), Limits{})

	const (
		vms = "projects/p/zones/z/instances/"
		r1  = "11111111-1111-4111-8111-111111111111"
		r2  = "22222222-2222-4222-8222-222222222222"
		r3  = "33333333-3333-4333-8333-333333333333"
	)

	for _, s := range []opdriver.Start{
		{Name: "other-type", Type: "delete", Target: vms + "vm1", RequestID: r1},
		{Name: "first", Type: "insert", Target: vms + "vm1", RequestID: r1},
		{Name: "second", Type: "insert", Target: vms + "vm1", RequestID: r1},
		{Name: "longer-name", Type: "insert", Target: vms + "vm10", RequestID: r2},
		{Name: "no-request", Type: "insert", Target: vms + "vm2"},
	} {
		s.Kind = opdriver.KindCompute
		_, err := m.Record(s)
		requireNoError(t, err)
	}

	for _, target := range []string{vms + "vm1", vms} {
		op, err := m.FirstOperation(ctx, r1, "insert", target)
		requireNoError(t, err)
		assertEqual(t, op.Name, "first")
	}

	for _, c := range [][3]string{
		{r3, "insert", vms}, {r1, "start", vms}, {r1, "insert", "projects/p2/zones/z/instances/"},
		{r2, "insert", vms + "vm1"},
	} {
		_, err := m.FirstOperation(ctx, c[0], c[1], c[2])
		assertNotFound(t, err)
	}

	for _, id := range []string{"", "r1", r1[1:], zeroUUID} {
		_, err := m.FirstOperation(ctx, id, "insert", vms)
		assertEqual(t, cerrors.GetCode(err), cerrors.InvalidArgument)
	}
}

// TestRecordReplacesSameName: a reused name keeps one record, the newest,
// also when it moves to another parent.
func TestRecordReplacesSameName(t *testing.T) {
	m := New(testClock(), Limits{})

	record(t, m, testParent, "a")
	record(t, m, testParent, "b")
	record(t, m, testParent, "a")
	assertEqual(t, ids(t, m, testParent, opdriver.Filter{}), "b a")

	_, err := m.Record(opdriver.Start{Name: testParent + "/operations/a", Kind: opdriver.KindLRO, Parent: "projects/other"})
	requireNoError(t, err)
	assertEqual(t, ids(t, m, testParent, opdriver.Filter{}), "b")
	assertEqual(t, ids(t, m, "projects/other", opdriver.Filter{}), "a")
}

func TestCancelAndDeleteOperation(t *testing.T) {
	ctx := context.Background()
	m := New(testClock(), Limits{})

	// A finished operation keeps its result when canceled.
	doneName := record(t, m, testParent, "done").Name

	doneOp, err := m.CancelOperation(ctx, doneName)
	requireNoError(t, err)

	if doneOp.Canceled {
		t.Error("finished operation was marked canceled")
	}

	// A pending operation is marked canceled.
	pending := fullStart()
	pending.Name = testParent + "/operations/a"
	pending.PendingUntil = m.clock.Now().Add(time.Minute)

	_, err = m.Record(pending)
	requireNoError(t, err)

	name := pending.Name

	op, err := m.CancelOperation(ctx, name)
	requireNoError(t, err)

	got, err := m.GetOperation(ctx, name)
	requireNoError(t, err)
	assertEqual(t, got, op)

	if !got.Canceled {
		t.Error("the pending record is not canceled")
	}

	requireNoError(t, m.DeleteOperation(ctx, name))
	assertNotFound(t, m.DeleteOperation(ctx, name))

	_, err = m.CancelOperation(ctx, name)
	assertNotFound(t, err)
	assertEqual(t, ids(t, m, testParent, opdriver.Filter{}), "done")
}

func TestLimitsDropOldest(t *testing.T) {
	const other = "projects/other"

	m := New(testClock(), Limits{PerParent: 2})
	record(t, m, testParent, "a")
	record(t, m, other, "x")
	record(t, m, testParent, "b")
	record(t, m, testParent, "c")
	assertEqual(t, ids(t, m, testParent, opdriver.Filter{}), "b c")
	assertEqual(t, ids(t, m, other, opdriver.Filter{}), "x")

	m = New(testClock(), Limits{Total: 2})
	record(t, m, testParent, "a")
	record(t, m, other, "x")
	record(t, m, testParent, "b")
	assertEqual(t, ids(t, m, testParent, opdriver.Filter{}), "b")
	assertEqual(t, ids(t, m, other, opdriver.Filter{}), "x")

	record(t, m, testParent, "b")
	assertEqual(t, ids(t, m, other, opdriver.Filter{}), "x")
}

// TestOperationsAreCopies: neither the caller's Start nor a returned record
// shares memory with the registry.
func TestOperationsAreCopies(t *testing.T) {
	ctx := context.Background()
	m := New(testClock(), Limits{})
	start := fullStart()

	recorded, err := m.Record(start)
	requireNoError(t, err)

	scribble := func(e *opdriver.Error, res []opdriver.Resource, result, detail json.RawMessage) {
		e.Message, res[0].ID, result[0], detail[0] = "changed", "changed", 'X', 'X'
	}

	scribble(start.Err, start.Resources, start.Result, start.Detail)
	scribble(recorded.Err, recorded.Resources, recorded.Result, recorded.Detail)

	got, err := m.GetOperation(ctx, start.Name)
	requireNoError(t, err)
	scribble(got.Err, got.Resources, got.Result, got.Detail)

	list, err := m.ListOperations(ctx, testParent, opdriver.Filter{})
	requireNoError(t, err)
	scribble(list[0].Err, list[0].Resources, list[0].Result, list[0].Detail)

	canceled, err := m.CancelOperation(ctx, start.Name)
	requireNoError(t, err)

	want := fullStart()
	assertEqual(t, canceled.Err, want.Err)
	assertEqual(t, canceled.Resources, want.Resources)
	assertEqual(t, canceled.Result, want.Result)
	assertEqual(t, canceled.Detail, want.Detail)
}

// TestOperationsSurviveRestore: the restored registry holds the same records,
// drops its own, and never reuses a sequence number, not even one of a
// deleted record.
func TestOperationsSurviveRestore(t *testing.T) {
	ctx := context.Background()
	m := New(testClock(), Limits{})

	_, err := m.Record(fullStart())
	requireNoError(t, err)

	record(t, m, "projects/other", "x")

	last := record(t, m, testParent, "deleted")
	requireNoError(t, m.DeleteOperation(ctx, last.Name))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := New(testClock(), Limits{})
	record(t, restored, testParent, "own")
	requireNoError(t, restored.Restore(ctx, seg))

	want, err := m.ListOperations(ctx, "projects", opdriver.Filter{ParentPrefix: true})
	requireNoError(t, err)

	got, err := restored.ListOperations(ctx, "projects", opdriver.Filter{ParentPrefix: true})
	requireNoError(t, err)
	assertEqual(t, got, want)

	if op := record(t, restored, testParent, "next"); op.Seq != last.Seq+1 {
		t.Errorf("Seq after restore = %d, want %d", op.Seq, last.Seq+1)
	}

	capped := New(testClock(), Limits{Total: 1})
	requireNoError(t, capped.Restore(ctx, seg))
	assertEqual(t, ids(t, capped, "projects", opdriver.Filter{ParentPrefix: true}), "x")

	if err := m.Restore(ctx, snapshot.Segment{State: json.RawMessage(`[`)}); err == nil {
		t.Error("Restore of broken JSON succeeded")
	}
}

func TestConcurrentOperations(t *testing.T) {
	ctx := context.Background()
	m := New(testClock(), Limits{PerParent: 20, Total: 30})

	var wg sync.WaitGroup

	for w := range 4 {
		wg.Go(func() {
			for i := range 100 {
				start := fullStart()
				start.Name = fmt.Sprintf("operations/%d", i)
				start.Parent = fmt.Sprintf("projects/%d", w)

				if _, err := m.Record(start); err != nil {
					t.Error(err)
				}

				if _, err := m.CancelOperation(ctx, start.Name); err != nil && !cerrors.IsNotFound(err) {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			for i := range 100 {
				if _, err := m.ListOperations(ctx, "projects", opdriver.Filter{ParentPrefix: true}); err != nil {
					t.Error(err)
				}

				if _, err := m.GetOperation(ctx, fmt.Sprintf("operations/%d", i)); err != nil && !cerrors.IsNotFound(err) {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			for range 10 {
				if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
					t.Error(err)
				}
			}
		})
	}

	wg.Wait()

	ops, err := m.ListOperations(ctx, "projects", opdriver.Filter{ParentPrefix: true})
	requireNoError(t, err)

	if len(ops) == 0 || len(ops) > 30 {
		t.Errorf("%d records, want at most the Total cap of 30", len(ops))
	}

	for i := range ops {
		if _, err := m.GetOperation(ctx, ops[i].Name); err != nil || (i > 0 && ops[i].Seq <= ops[i-1].Seq) {
			t.Errorf("record %d (%s, Seq %d) is missing or out of order: %v", i, ops[i].Name, ops[i].Seq, err)
		}
	}
}

// TestOperationRegistryRetention: a parent keeps its newest records up to the
// cap, a delete makes room, and another parent is not touched.
func TestOperationRegistryRetention(t *testing.T) {
	const (
		limit = 500
		extra = 25
		zone  = "projects/p/zones/z"
	)

	m := New(testClock(), Limits{PerParent: limit})
	other := record(t, m, "projects/p/global", "other")

	minted := make([]string, 0, limit+extra)
	for i := range limit + extra {
		minted = append(minted, record(t, m, zone, fmt.Sprintf("op-%d", i)).Name)
	}

	got, err := m.ListOperations(context.Background(), zone, opdriver.Filter{})
	requireNoError(t, err)

	names := make([]string, 0, len(got))
	for i := range got {
		names = append(names, got[i].Name)
	}

	assertEqual(t, names, minted[extra:])

	for _, name := range minted[:extra] {
		_, err := m.GetOperation(context.Background(), name)
		assertNotFound(t, err)
	}

	_, err = m.GetOperation(context.Background(), other.Name)
	requireNoError(t, err)

	requireNoError(t, m.DeleteOperation(context.Background(), minted[len(minted)-1]))
	record(t, m, zone, "next")

	_, err = m.GetOperation(context.Background(), minted[extra])
	requireNoError(t, err)

	got, err = m.ListOperations(context.Background(), zone, opdriver.Filter{})
	requireNoError(t, err)
	assertEqual(t, len(got), limit)
}

// TestOperationRegistryCreateDeleteBounded: a deleted record leaves nothing
// behind, and neither does a parent without records.
func TestOperationRegistryCreateDeleteBounded(t *testing.T) {
	m := New(testClock(), Limits{PerParent: 500})
	keep := record(t, m, testParent, "keep")

	for i := range 10000 {
		op := record(t, m, testParent, fmt.Sprintf("op-%d", i))
		requireNoError(t, m.DeleteOperation(context.Background(), op.Name))
	}

	assertEqual(t, m.parents[testParent], []string{keep.Name})
	assertEqual(t, m.records.Len(), 1)

	_, err := m.GetOperation(context.Background(), keep.Name)
	requireNoError(t, err)

	requireNoError(t, m.DeleteOperation(context.Background(), keep.Name))
	assertEqual(t, len(m.parents), 0)
}

func TestMutationScopeChecksCurrentOwner(t *testing.T) {
	m := New(testClock(), Limits{})
	op := record(t, m, testParent, "reused")
	ctx := opdriver.WithMutationScope(t.Context(), opdriver.MutationScope{Owner: op.Service})

	replacement, err := m.Record(opdriver.Start{
		Name: op.Name, Kind: op.Kind, Service: "another", PendingUntil: m.clock.Now().Add(time.Minute),
	})
	requireNoError(t, err)

	_, err = m.CancelOperation(ctx, op.Name)
	assertNotFound(t, err)
	assertNotFound(t, m.DeleteOperation(ctx, op.Name))

	got, err := m.GetOperation(t.Context(), op.Name)
	requireNoError(t, err)
	assertEqual(t, *got, replacement)
}
