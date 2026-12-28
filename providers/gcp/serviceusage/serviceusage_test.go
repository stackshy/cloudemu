package serviceusage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/serviceusage/catalog"
	rmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/serviceusage/driver"
)

const (
	served    = "container.googleapis.com"
	notServed = "cloudbuild.googleapis.com"
	ghost     = "nope.googleapis.com"
)

// fakeProjects holds the state of each project. The number of "made" is 42.
type fakeProjects map[string]scope.State

func (fakeProjects) id(idOrNumber string) string {
	if idOrNumber == "42" {
		return "made"
	}

	return idOrNumber
}

func (f fakeProjects) State(_ context.Context, s scope.Scope) (scope.State, bool) {
	st, ok := f[f.id(s.Project)]

	return st, ok
}

func (f fakeProjects) GetProject(_ context.Context, idOrNumber string) (*rmdriver.Project, error) {
	id := f.id(idOrNumber)
	if id == "made" {
		return &rmdriver.Project{ID: id, Number: "42"}, nil
	}

	return &rmdriver.Project{ID: id, Number: "7"}, nil
}

// newMock knows the projects the tests use, and "deleted", which is pending
// deletion.
func newMock() *Mock {
	projects := fakeProjects{"deleted": scope.StateDeleteRequested}
	for _, id := range []string{"made", "other", "p", "gone", "p0", "p1", "p2", "p3"} {
		projects[id] = scope.StateActive
	}

	return New(projects)
}

func state(t *testing.T, m *Mock, project, service string) string {
	t.Helper()

	s, err := m.GetService(t.Context(), project, service)
	if err != nil {
		t.Fatal(err)
	}

	return s.State
}

func assertCode(t *testing.T, err error, want cerrors.Code) {
	t.Helper()

	if cerrors.GetCode(err) != want {
		t.Errorf("error = %v, want code %v", err, want)
	}
}

func TestEnableDisable(t *testing.T) {
	m := newMock()

	if got := state(t, m, "made", served); got != driver.StateEnabled {
		t.Errorf("served API = %s, want ENABLED", got)
	}

	if got := state(t, m, "made", notServed); got != driver.StateDisabled {
		t.Errorf("API not served = %s, want DISABLED", got)
	}

	c, err := m.EnableService(t.Context(), "made", notServed)
	if err != nil || !c.Changed || c.Services[0].State != driver.StateEnabled || c.Services[0].Project != "42" {
		t.Fatalf("enable = %+v, %v", c, err)
	}

	if c, err = m.EnableService(t.Context(), "made", notServed); err != nil || c.Changed {
		t.Errorf("second enable = %+v, %v; want no change", c, err)
	}

	// The project number names the same project; another project keeps its state.
	if got := state(t, m, "42", notServed); got != driver.StateEnabled {
		t.Errorf("by number = %s, want ENABLED", got)
	}

	if got := state(t, m, "other", notServed); got != driver.StateDisabled {
		t.Errorf("other project = %s, want DISABLED", got)
	}

	in := driver.DisableServiceInput{Project: "made", Service: notServed}
	if c, err = m.DisableService(t.Context(), in); err != nil || c.Services[0].State != driver.StateDisabled {
		t.Errorf("disable = %+v, %v", c, err)
	}

	_, err = m.DisableService(t.Context(), in)
	assertCode(t, err, cerrors.FailedPrecondition)

	in.CheckIfServiceHasUsage = "MAYBE"
	_, err = m.DisableService(t.Context(), in)
	assertCode(t, err, cerrors.InvalidArgument)

	if len(m.states) != 0 {
		t.Errorf("states = %v, want none for the default state", m.states)
	}
}

// TestProjectMustExist: no call works in a project nobody created or that is
// pending deletion.
func TestProjectMustExist(t *testing.T) {
	m := newMock()
	ctx := t.Context()

	calls := map[string]func(project string) error{
		"get":    func(p string) error { _, err := m.GetService(ctx, p, served); return err },
		"list":   func(p string) error { _, err := m.ListServices(ctx, driver.ListServicesInput{Project: p}); return err },
		"enable": func(p string) error { _, err := m.EnableService(ctx, p, notServed); return err },
		"batch enable": func(p string) error {
			_, err := m.BatchEnableServices(ctx, p, []string{notServed})
			return err
		},
		"disable": func(p string) error {
			_, err := m.DisableService(ctx, driver.DisableServiceInput{Project: p, Service: served})
			return err
		},
		"batch get": func(p string) error {
			_, err := m.BatchGetServices(ctx, p, []string{"projects/" + p + "/services/" + served})
			return err
		},
	}

	for name, call := range calls {
		for project, want := range map[string]string{
			"never-created": rmdriver.ReasonProjectNotFound, "deleted": rmdriver.ReasonProjectPendingDeletion,
		} {
			if err := call(project); cerrors.ReasonOf(err) != want {
				t.Errorf("%s in %s: %v, want reason %s", name, project, err, want)
			}
		}
	}

	if len(m.states) != 0 {
		t.Errorf("states = %v, want none", m.states)
	}
}

func TestUnknownService(t *testing.T) {
	m := newMock()

	calls := map[string]func() error{
		"get":    func() error { _, err := m.GetService(t.Context(), "p", ghost); return err },
		"enable": func() error { _, err := m.EnableService(t.Context(), "p", ghost); return err },
		"disable": func() error {
			_, err := m.DisableService(t.Context(), driver.DisableServiceInput{Project: "p", Service: ghost})
			return err
		},
		"batch enable": func() error {
			_, err := m.BatchEnableServices(t.Context(), "p", []string{notServed, ghost})
			return err
		},
		"batch get": func() error {
			_, err := m.BatchGetServices(t.Context(), "p", []string{"projects/p/services/" + ghost})
			return err
		},
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			assertCode(t, err, cerrors.PermissionDenied)

			if names, ok := cerrors.DetailOf[driver.UnknownServices](err); !ok || !slices.Equal(names, []string{ghost}) {
				t.Errorf("detail = %v, want %s", names, ghost)
			}
		})
	}

	// A batch is atomic.
	if got := state(t, m, "p", notServed); got != driver.StateDisabled {
		t.Errorf("after a failed batch = %s, want DISABLED", got)
	}
}

func TestBatches(t *testing.T) {
	m := newMock()

	c, err := m.BatchEnableServices(t.Context(), "made", []string{notServed, served, notServed})
	if err != nil || !c.Changed || len(c.Services) != 2 {
		t.Fatalf("batch enable = %+v, %v; want two services", c, err)
	}

	got, err := m.BatchGetServices(t.Context(), "made", []string{"projects/42/services/" + notServed, "projects/made/services/" + served})
	if err != nil || len(got) != 2 || got[0].Name != notServed || got[0].State != driver.StateEnabled {
		t.Errorf("batch get = %+v, %v", got, err)
	}

	for name, names := range map[string][]string{
		"none":          nil,
		"too many":      slices.Repeat([]string{"projects/made/services/" + served}, driver.MaxBatchGet+1),
		"no project":    {served},
		"other project": {"projects/other/services/" + served},
	} {
		if _, err := m.BatchGetServices(t.Context(), "made", names); !cerrors.IsInvalidArgument(err) {
			t.Errorf("batch get %s: %v, want InvalidArgument", name, err)
		}
	}

	for _, n := range []int{0, driver.MaxBatchEnable + 1} {
		_, err := m.BatchEnableServices(t.Context(), "made", slices.Repeat([]string{served}, n))
		assertCode(t, err, cerrors.InvalidArgument)
	}
}

func TestListServices(t *testing.T) {
	m := newMock()

	count := map[string]int{}

	for _, filter := range []string{"", "state:ENABLED", "state:DISABLED"} {
		in := driver.ListServicesInput{Project: "p", Filter: filter, PageSize: 7}
		last := ""

		for {
			page, err := m.ListServices(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}

			for _, s := range page.Services {
				if s.Name <= last || filter != "" && filter != "state:"+s.State {
					t.Errorf("filter %q: %s (%s) after %s", filter, s.Name, s.State, last)
				}

				last = s.Name
				count[filter]++
			}

			if in.PageToken = page.NextPageToken; in.PageToken == "" {
				break
			}
		}
	}

	if all := catalog.Len(); count[""] != all || count["state:ENABLED"] == 0 || count["state:ENABLED"]+count["state:DISABLED"] != all {
		t.Errorf("counts = %v, want %d in all", count, all)
	}

	page, err := m.ListServices(t.Context(), driver.ListServicesInput{Project: "p"})
	if err != nil || len(page.Services) != driver.DefaultPageSize {
		t.Errorf("default page = %d services, %v", len(page.Services), err)
	}

	for _, in := range []driver.ListServicesInput{
		{PageSize: driver.MaxPageSize + 1}, {PageSize: -1}, {Filter: "name:x"}, {PageToken: "!"},
	} {
		_, err := m.ListServices(t.Context(), in)
		assertCode(t, err, cerrors.InvalidArgument)
	}
}

func TestSnapshotRestore(t *testing.T) {
	m := newMock()

	if _, err := m.EnableService(t.Context(), "made", notServed); err != nil {
		t.Fatal(err)
	}

	if _, err := m.DisableService(t.Context(), driver.DisableServiceInput{Project: "made", Service: served}); err != nil {
		t.Fatal(err)
	}

	seg, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fresh := newMock()
	if _, err := fresh.EnableService(t.Context(), "gone", notServed); err != nil {
		t.Fatal(err)
	}

	if err := fresh.Restore(t.Context(), seg); err != nil {
		t.Fatal(err)
	}

	if a, b := state(t, fresh, "made", notServed), state(t, fresh, "made", served); a != driver.StateEnabled || b != driver.StateDisabled {
		t.Errorf("restored = %s, %s; want ENABLED, DISABLED", a, b)
	}

	if got := state(t, fresh, "gone", notServed); got != driver.StateDisabled {
		t.Errorf("state from before the restore = %s, want DISABLED", got)
	}

	// An empty snapshot leaves a backend that takes writes.
	if err := fresh.Restore(t.Context(), snapshot.Segment{State: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}

	if _, err := fresh.EnableService(t.Context(), "made", notServed); err != nil {
		t.Fatal(err)
	}

	if err := fresh.Restore(t.Context(), snapshot.Segment{State: []byte(`[`)}); err == nil {
		t.Error("a broken snapshot was restored")
	}
}

// TestConcurrentChanges runs every call at once; -race checks the locking.
func TestConcurrentChanges(t *testing.T) {
	m := newMock()

	var wg sync.WaitGroup

	for i := range 16 {
		wg.Go(func() {
			project := fmt.Sprintf("p%d", i%4)

			_, enableErr := m.EnableService(t.Context(), project, notServed)
			_, disableErr := m.DisableService(t.Context(), driver.DisableServiceInput{Project: project, Service: notServed})
			_, listErr := m.ListServices(t.Context(), driver.ListServicesInput{Project: project})
			_, snapErr := m.Snapshot(t.Context(), snapshot.Options{})

			if cerrors.IsFailedPrecondition(disableErr) { // another goroutine was faster
				disableErr = nil
			}

			if err := errors.Join(enableErr, disableErr, listErr, snapErr); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()
}
