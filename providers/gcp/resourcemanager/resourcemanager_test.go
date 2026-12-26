package resourcemanager

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

func newTestAPI() (*API, *operations.Mock) {
	opts := config.NewOptions(config.WithClock(config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))))
	ops := operations.New(opts.Clock, operations.Limits{})

	return NewAPI(New(opts, ops), intercept.New(opts, "gcp", intercept.WithOperations(ops)), "resourcemanager"), ops
}

// TestProjectOperations: each change records its operation with the project it
// left, and a refused change records none.
func TestProjectOperations(t *testing.T) {
	api, ops := newTestAPI()
	ctx := t.Context()

	p, err := api.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}

	labels := map[string]string{"env": "prod"}
	for _, change := range []func() error{
		func() error {
			_, err := api.UpdateProject(ctx, "proj-1", &driver.UpdateProjectInput{Labels: &labels})
			return err
		},
		func() error {
			_, err := api.MoveProject(ctx, "proj-1", driver.ResourceID{Type: "folder", ID: "2"})
			return err
		},
		func() error { _, err := api.DeleteProject(ctx, "proj-1"); return err },
		func() error { _, err := api.UndeleteProject(ctx, "proj-1"); return err },
		func() error {
			_, err := api.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-2", OperationKind: driver.OperationV1Create})
			return err
		},
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := api.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"}); err == nil {
		t.Fatal("create of an existing project succeeded")
	}

	all, err := ops.ListOperations(ctx, "", opdriver.Filter{Service: driver.OperationService})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"cp", "up", "mp", "dp", "ud", "pc"}
	if len(all) != len(want) {
		t.Fatalf("operations = %+v, want the types %v", all, want)
	}

	for i, op := range all {
		if op.Type != want[i] || !strings.HasPrefix(op.Name, "operations/"+want[i]+".") {
			t.Errorf("operation %d = %s of type %s, want type %s", i, op.Name, op.Type, want[i])
		}
	}

	var left driver.Project
	if err := json.Unmarshal(all[0].Result, &left); err != nil {
		t.Fatal(err)
	}

	if all[0].Target != "projects/proj-1" || all[0].TargetID != p.Number || left.State != driver.StateActive || left.Labels != nil {
		t.Errorf("create operation = %+v with project %+v", all[0], left)
	}
}

// TestRecordOperation: an operation recorded by hand reads back like one a
// change left, and an unknown name is NotFound.
func TestRecordOperation(t *testing.T) {
	api, _ := newTestAPI()
	ctx := t.Context()

	name := api.RecordOperation(ctx, driver.Operation{Kind: driver.OperationMove, Project: &driver.Project{ID: "proj-1"}})

	got, err := api.GetOperation(ctx, name)
	if err != nil || got.Kind != driver.OperationMove || got.Project.ID != "proj-1" {
		t.Errorf("GetOperation(%q) = %+v, %v", name, got, err)
	}

	if _, err := api.GetOperation(ctx, "operations/mp.1"); !cerrors.IsNotFound(err) {
		t.Errorf("unknown operation: %v, want NotFound", err)
	}
}

// TestProjectSnapshot: projects survive a round trip, and a new project does
// not get the number of a restored one.
func TestProjectSnapshot(t *testing.T) {
	src, dst := New(config.NewOptions(), nil), New(config.NewOptions(), nil)
	ctx := t.Context()

	want, err := src.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1", Labels: map[string]string{"env": "dev"}})
	if err != nil {
		t.Fatal(err)
	}

	state, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := dst.Restore(ctx, state); err != nil {
		t.Fatal(err)
	}

	got, err := dst.GetProject(ctx, "proj-1")
	if err != nil || got.Number != want.Number || got.Labels["env"] != "dev" || !got.Created.Equal(want.Created) {
		t.Errorf("restored project = %+v, %v; want %+v", got, err, want)
	}

	next, err := dst.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-2"})
	if err != nil || next.Number == want.Number {
		t.Errorf("next project = %+v, %v; want a new number", next, err)
	}
}

// TestSoftDeleteUsesClock: a deleted project can be restored for 30 days of the
// provider's clock. After that it is gone and its id stays taken.
func TestSoftDeleteUsesClock(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clock))
	m := New(opts, operations.New(clock, operations.Limits{}))
	ctx := t.Context()

	if _, err := m.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"}); err != nil {
		t.Fatal(err)
	}

	for _, wait := range []time.Duration{30*24*time.Hour - time.Second, 30 * 24 * time.Hour} {
		if _, err := m.DeleteProject(ctx, "proj-1"); err != nil {
			t.Fatal(err)
		}

		clock.Advance(wait)

		_, err := m.UndeleteProject(ctx, "proj-1")
		if gone := wait >= retention; gone != (cerrors.ReasonOf(err) == driver.ReasonProjectNotFound) || !gone && err != nil {
			t.Fatalf("undelete after %s: %v", wait, err)
		}
	}

	if _, err := m.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"}); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create with the id of a purged project = %v, want AlreadyExists", err)
	}
}

// TestPendingDeletionRejected: the state of a project decides whether a call in
// it goes on, by id and by number.
func TestPendingDeletionRejected(t *testing.T) {
	m := New(config.NewOptions(config.WithProjectID("own"), config.WithGCPProjects("extra")), nil)
	ctx := t.Context()

	p, err := m.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}

	check := func(project, want string) {
		t.Helper()

		if err := driver.CheckProject(ctx, m, project); cerrors.ReasonOf(err) != want || (want == "") != (err == nil) {
			t.Errorf("CheckProject(%s) = %v, want reason %q", project, err, want)
		}
	}

	for _, live := range []string{"own", driver.DefaultProjectNumber, "extra", "debian-cloud", "proj-1", p.Number} {
		check(live, "")
	}

	check("never-created", driver.ReasonProjectNotFound)

	if _, err := m.DeleteProject(ctx, "proj-1"); err != nil {
		t.Fatal(err)
	}

	check("proj-1", driver.ReasonProjectPendingDeletion)
	check(p.Number, driver.ReasonProjectPendingDeletion)

	if _, err := m.UndeleteProject(ctx, "proj-1"); err != nil {
		t.Fatal(err)
	}

	check("proj-1", "")
}

// TestImageProjects: Google's image projects can be read, are in no list and
// take no change.
func TestImageProjects(t *testing.T) {
	m := New(config.NewOptions(config.WithProjectID("own")), nil)
	ctx := t.Context()

	if p, err := m.GetProject(ctx, "debian-cloud"); err != nil || p.State != driver.StateActive {
		t.Errorf("GetProject(debian-cloud) = %+v, %v", p, err)
	}

	if _, err := m.DeleteProject(ctx, "debian-cloud"); !cerrors.IsPermissionDenied(err) {
		t.Errorf("delete of debian-cloud = %v, want PermissionDenied", err)
	}

	if _, err := m.CreateProject(ctx, &driver.CreateProjectInput{ID: "debian-cloud"}); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create of debian-cloud = %v, want AlreadyExists", err)
	}

	all, err := m.ListProjects(ctx, &driver.ListProjectsInput{})
	if err != nil || len(all) != 1 || all[0].ID != "own" {
		t.Errorf("ListProjects = %+v, %v, want the provider's own project", all, err)
	}
}

// TestRestoreKeepsOwnProject: a snapshot of a version without preset projects
// restores with the provider's own project in place.
func TestRestoreKeepsOwnProject(t *testing.T) {
	m := New(config.NewOptions(config.WithProjectID("own")), nil)

	if err := m.Restore(t.Context(), snapshot.Segment{State: json.RawMessage(`{"projects":{}}`)}); err != nil {
		t.Fatal(err)
	}

	if p, err := m.GetProject(t.Context(), "own"); err != nil || p.Number != driver.DefaultProjectNumber {
		t.Errorf("GetProject(own) = %+v, %v", p, err)
	}
}
