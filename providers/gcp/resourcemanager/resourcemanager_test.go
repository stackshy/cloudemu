package resourcemanager

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func newTestMock() (*Mock, *operations.Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	ops := operations.New(clock, operations.Limits{})

	return New(clock, ops), ops, clock
}

// TestProjectOperations: a change records its operation with the project it
// left; the v1 calls that answer without one record nothing.
func TestProjectOperations(t *testing.T) {
	m, ops, _ := newTestMock()

	p, op, err := m.Create(&Project{ID: "proj-1"}, OperationCreate)
	if err != nil {
		t.Fatal(err)
	}

	relabel := func(p *Project) { p.Labels = map[string]string{"env": "prod"} }

	if _, _, err := m.Update("proj-1", OperationUpdate, relabel); err != nil {
		t.Fatal(err)
	}

	if _, rec, err := m.Remove("proj-1", NoOperation); err != nil || rec != nil {
		t.Fatalf("remove without an operation = %+v, %v", rec, err)
	}

	if _, _, err := m.Update("proj-1", OperationUpdate, relabel); err == nil {
		t.Fatal("update of a deleted project succeeded")
	}

	got, err := ops.GetOperation(t.Context(), op.Name)
	if err != nil {
		t.Fatal(err)
	}

	var left Project
	if err := json.Unmarshal(got.Result, &left); err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(got.Name, "operations/cp.") || got.Service != OperationService || got.Type != OperationCreate ||
		got.Target != "projects/proj-1" || got.TargetID != p.Number || left.State != StateActive || left.Labels != nil {
		t.Errorf("operation = %+v with project %+v", got, left)
	}

	all, err := ops.ListOperations(t.Context(), "", opdriver.Filter{Service: OperationService})
	if err != nil || len(all) != 2 || all[1].Type != OperationUpdate {
		t.Errorf("operations = %+v, %v; want the create and the update", all, err)
	}
}

// TestNoRecorder: without a registry a change still answers with its
// operation.
func TestNoRecorder(t *testing.T) {
	m := New(config.RealClock{}, nil)

	_, op, err := m.Create(&Project{ID: "proj-1"}, OperationV1Create)
	if err != nil || op == nil || !op.Done || !strings.HasPrefix(op.Name, "operations/pc.") {
		t.Fatalf("operation = %+v, %v", op, err)
	}
}

// TestProjectSnapshot: projects survive a round trip, and a new project does
// not get the number of a restored one.
func TestProjectSnapshot(t *testing.T) {
	src, _, clock := newTestMock()

	want, _, err := src.Create(&Project{ID: "proj-1", Labels: map[string]string{"env": "dev"}}, OperationCreate)
	if err != nil {
		t.Fatal(err)
	}

	state, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(clock, nil)
	if err := dst.Restore(t.Context(), state); err != nil {
		t.Fatal(err)
	}

	got := dst.Get("proj-1")
	if got.Number != want.Number || got.Labels["env"] != "dev" || !got.Created.Equal(want.Created) {
		t.Errorf("restored project = %+v, want %+v", got, want)
	}

	next, _, err := dst.Create(&Project{ID: "proj-2"}, OperationCreate)
	if err != nil || next.Number == want.Number {
		t.Errorf("next project = %+v, %v; want a new number", next, err)
	}
}

// TestNumberFreeAfterOldSnapshot: a snapshot from before the numbers moved to
// the shared id counter can hold the counter's next number. A new project
// skips it.
func TestNumberFreeAfterOldSnapshot(t *testing.T) {
	m, _, _ := newTestMock()

	n, err := strconv.ParseUint(nextNumber(numberBase), 10, 64)
	if err != nil {
		t.Fatal(err)
	}

	taken := strconv.FormatUint(n+1, 10)
	old := `{"projects":{"old-proj":{"ID":"old-proj","Number":"` + taken + `","State":"ACTIVE"}},"ops":{},"seq":1}`

	if err := m.Restore(t.Context(), snapshot.Segment{State: []byte(old)}); err != nil {
		t.Fatal(err)
	}

	p, _, err := m.Create(&Project{ID: "new-proj"}, OperationCreate)
	if err != nil || p.Number == taken {
		t.Errorf("new project = %+v, %v; want a number other than %s", p, err, taken)
	}
}
