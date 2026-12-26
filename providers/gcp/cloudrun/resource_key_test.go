package cloudrun

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func webIn(project, location string) driver.ServiceConfig {
	cfg := svcCfg()
	cfg.Project, cfg.Location = project, location
	cfg.Containers[0].Image = project + "/" + location

	return cfg
}

func TestServiceNameResolution(t *testing.T) {
	m := newMock(t, nil) // default project mock-project
	ctx := context.Background()

	for _, at := range [][2]string{{"a", "europe-west1"}, {"a", "us-central1"}, {"a", "asia-east1"}, {"b", "us-east1"}} {
		_, err := m.CreateService(ctx, webIn(at[0], at[1]))
		requireNoError(t, err)
	}

	image := func(ctx context.Context, name string) string {
		t.Helper()

		svc, err := m.GetService(ctx, name)
		requireNoError(t, err)

		return svc.Containers[0].Image
	}

	for name, want := range map[string]string{
		"web": "a/us-central1", // the default region wins over the first by name
		"projects/a/locations/europe-west1/services/web": "a/europe-west1",
		"projects/b/locations/us-east1/services/web":     "b/us-east1",
	} {
		if got := image(ctx, name); got != want {
			t.Errorf("GetService(%q) = %s, want %s", name, got, want)
		}
	}

	if got := image(projectctx.WithProject(ctx, "b"), "web"); got != "b/us-east1" {
		t.Errorf("bare id in project b = %s", got)
	}

	_, err := m.GetService(projectctx.WithProject(ctx, "c"), "web")
	wantCode(t, err, cerrors.NotFound, "web")
	_, err = m.GetService(ctx, "projects/b/locations/us-central1/services/web")
	wantCode(t, err, cerrors.NotFound, "web")

	// The default project wins over every other.
	bare := webIn("", "")
	_, err = m.CreateService(ctx, bare)
	requireNoError(t, err)

	svc, err := m.GetService(ctx, "web")
	requireNoError(t, err)

	if svc.Project != "mock-project" || svc.Location != "us-central1" || !svc.LocationDefaulted {
		t.Fatalf("bare create = %s/%s defaulted=%v", svc.Project, svc.Location, svc.LocationDefaulted)
	}

	_, err = m.CreateService(ctx, bare)
	wantCode(t, err, cerrors.AlreadyExists, "web")
}

func TestHandlerScope(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()
	answer := func(body string) driver.HandlerFunc {
		return func(context.Context, driver.InvokeRequest) (driver.InvokeResponse, error) {
			return driver.InvokeResponse{Body: []byte(body)}, nil
		}
	}

	const (
		one = "projects/a/locations/us-east1/services/web"
		two = "projects/a/locations/us-west1/services/web"
	)

	for _, region := range []string{"us-east1", "us-west1"} {
		_, err := m.CreateService(ctx, webIn("a", region))
		requireNoError(t, err)
	}

	invoke := func(name string) string {
		t.Helper()

		resp, err := m.Invoke(ctx, name, driver.InvokeRequest{})
		requireNoError(t, err)

		return string(resp.Body)
	}

	m.RegisterHandler("web", answer("any"))
	m.RegisterHandler(two, answer("west"))

	if a, b := invoke(one), invoke(two); a != "any" || b != "west" {
		t.Fatalf("invoke = %q, %q", a, b)
	}

	// The bare handler lives until the last service of that id is gone.
	requireNoError(t, m.DeleteService(ctx, two))

	if got := invoke(one); got != "any" {
		t.Fatalf("after deleting the namesake = %q", got)
	}

	requireNoError(t, m.DeleteService(ctx, one))

	_, err := m.CreateService(ctx, webIn("a", "us-west1"))
	requireNoError(t, err)

	if got := invoke(two); !strings.HasPrefix(got, "Hello from") {
		t.Fatalf("recreated service inherited a handler: %q", got)
	}
}

// TestRestoreLegacySnapshot loads a snapshot written when resources were keyed
// by bare id and executions and revisions carried no scope.
func TestRestoreLegacySnapshot(t *testing.T) {
	const legacy = `{
		"jobs": {"batch": {"Name": "batch", "Project": "p", "Location": "europe-west1"}},
		"executions": {"batch-1": {"Name": "batch-1", "JobName": "batch", "Tasks": [{"Index": 0}]}},
		"services": {"web": {"Name": "web", "Project": "p", "Location": "europe-west1"},
			"lib": {"Name": "lib", "Location": "us-central1"}},
		"revisions": {"web-1": {"Name": "web-1", "Service": "web"}},
		"engineHandles": {"batch": ["h1"]}
	}`

	eng := &fakeEngine{}
	m := newMock(t, eng)
	ctx := context.Background()
	at := "projects/p/locations/europe-west1/"

	requireNoError(t, m.Restore(ctx, json.RawMessage(legacy)))

	revs, err := m.ListRevisions(ctx, at+"services/web")
	requireNoError(t, err)

	execs, err := m.ListExecutions(ctx, at+"jobs/batch")
	requireNoError(t, err)

	if len(revs) != 1 || len(execs) != 1 || len(execs[0].Tasks[0].UID) != 36 {
		t.Fatalf("revisions = %+v, executions = %+v", revs, execs)
	}

	_, err = m.GetService(ctx, "projects/mock-project/locations/us-central1/services/lib")
	requireNoError(t, err)

	requireNoError(t, m.DeleteJob(ctx, at+"jobs/batch"))

	if len(eng.stopped) != 1 || eng.stopped[0] != "h1" {
		t.Fatalf("stopped = %v", eng.stopped)
	}
}

func TestWildcardParentLists(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	for _, at := range [][2]string{{"p1", "us-central1"}, {"p1", "europe-west1"}, {"p2", "us-central1"}} {
		svc := webIn(at[0], at[1])
		svc.Name = "svc-" + at[1]
		_, err := m.CreateService(ctx, svc)
		requireNoError(t, err)

		job := jobCfg()
		job.Name = "job-" + at[1]
		job.Project, job.Location = at[0], at[1]
		job.TaskCount = 2
		_, err = m.CreateJob(ctx, job)
		requireNoError(t, err)

		_, err = m.RunJob(ctx, "projects/"+at[0]+"/locations/"+at[1]+"/jobs/"+job.Name)
		requireNoError(t, err)
	}

	revs, err := m.ListRevisions(ctx, "projects/p1/locations/us-central1/services/-")
	requireNoError(t, err)
	if len(revs) != 1 || revs[0].Location != "us-central1" || revs[0].Project != "p1" {
		t.Fatalf("revisions in us-central1 = %+v, want 1", revs)
	}

	revsAll, err := m.ListRevisions(ctx, "projects/p1/locations/-/services/-")
	requireNoError(t, err)
	if len(revsAll) != 2 {
		t.Fatalf("revisions across locations = %+v, want 2", revsAll)
	}

	execs, err := m.ListExecutions(ctx, "projects/p1/locations/us-central1/jobs/-")
	requireNoError(t, err)
	if len(execs) != 1 || execs[0].Location != "us-central1" || execs[0].Project != "p1" {
		t.Fatalf("executions in us-central1 = %+v, want 1", execs)
	}

	execsAll, err := m.ListExecutions(ctx, "projects/p1/locations/-/jobs/-")
	requireNoError(t, err)
	if len(execsAll) != 2 {
		t.Fatalf("executions across locations = %+v, want 2", execsAll)
	}

	tasks, err := m.ListTasks(ctx, "projects/p1/locations/us-central1/jobs/job-us-central1/executions/-")
	requireNoError(t, err)
	if len(tasks) != 2 {
		t.Fatalf("tasks for job executions/- = %+v, want 2", tasks)
	}

	tasksAll, err := m.ListTasks(ctx, "projects/p1/locations/-/jobs/-/executions/-")
	requireNoError(t, err)
	if len(tasksAll) != 4 {
		t.Fatalf("tasks across all = %+v, want 4", tasksAll)
	}

	if _, err := m.ListTasks(ctx, "projects/p1/locations/us-central1/jobs/missing/executions/-"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing job wildcard tasks err = %v, want NotFound", err)
	}

	_, err = m.ListTasks(ctx, "projects/p1/locations/us-central1/jobs/-/executions/missing")
	wantCode(t, err, cerrors.NotFound, `execution "missing" not found`)
}

func TestChildOpsRequireMatchingParent(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	svcA := webIn("p1", "us-central1")
	svcA.Name = "svc-a"
	createdA, err := m.CreateService(ctx, svcA)
	requireNoError(t, err)

	svcA.Containers[0].Image = "p1/us-central1:v2"
	_, err = m.UpdateService(ctx, svcA)
	requireNoError(t, err)

	svcB := webIn("p1", "us-central1")
	svcB.Name = "svc-b"
	_, err = m.CreateService(ctx, svcB)
	requireNoError(t, err)

	revA := createdA.LatestReadyRevision
	wrongSvc := "projects/p1/locations/us-central1/services/svc-b/revisions/" + revA
	missingSvc := "projects/p1/locations/us-central1/services/no-such-svc/revisions/" + revA
	rightSvc := "projects/p1/locations/us-central1/services/svc-a/revisions/" + revA

	for _, bad := range []string{wrongSvc, missingSvc} {
		if _, err := m.GetRevision(ctx, bad); !cerrors.IsNotFound(err) {
			t.Errorf("GetRevision(%q) = %v, want NotFound", bad, err)
		}

		if err := m.DeleteRevision(ctx, bad); !cerrors.IsNotFound(err) {
			t.Errorf("DeleteRevision(%q) = %v, want NotFound", bad, err)
		}
	}

	if _, err := m.GetRevision(ctx, rightSvc); err != nil {
		t.Fatalf("revision deleted or missing under true parent: %v", err)
	}

	jobA := jobCfg()
	jobA.Name, jobA.Project, jobA.Location = "job-a", "p1", "us-central1"
	_, err = m.CreateJob(ctx, jobA)
	requireNoError(t, err)

	jobB := jobCfg()
	jobB.Name, jobB.Project, jobB.Location = "job-b", "p1", "us-central1"
	_, err = m.CreateJob(ctx, jobB)
	requireNoError(t, err)

	exec, err := m.RunJob(ctx, "projects/p1/locations/us-central1/jobs/job-a")
	requireNoError(t, err)

	wrongJob := "projects/p1/locations/us-central1/jobs/job-b/executions/" + exec.Name
	missingJob := "projects/p1/locations/us-central1/jobs/no-such-job/executions/" + exec.Name
	rightJob := "projects/p1/locations/us-central1/jobs/job-a/executions/" + exec.Name

	for _, bad := range []string{wrongJob, missingJob} {
		if _, err := m.GetExecution(ctx, bad); !cerrors.IsNotFound(err) {
			t.Errorf("GetExecution(%q) = %v, want NotFound", bad, err)
		}

		if _, err := m.CancelExecution(ctx, bad); !cerrors.IsNotFound(err) {
			t.Errorf("CancelExecution(%q) = %v, want NotFound", bad, err)
		}

		if _, err := m.DeleteExecution(ctx, bad); !cerrors.IsNotFound(err) {
			t.Errorf("DeleteExecution(%q) = %v, want NotFound", bad, err)
		}

		if _, err := m.ListTasks(ctx, bad); !cerrors.IsNotFound(err) {
			t.Errorf("ListTasks(%q) = %v, want NotFound", bad, err)
		}

		if _, err := m.GetTask(ctx, bad+"/tasks/"+exec.Name+"-0"); !cerrors.IsNotFound(err) {
			t.Errorf("GetTask(%q) = %v, want NotFound", bad, err)
		}
	}

	if _, err := m.GetExecution(ctx, rightJob); err != nil {
		t.Fatalf("execution deleted or missing under true parent: %v", err)
	}
}
