package cloudrun_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	run "google.golang.org/api/run/v2"
)

func wantAPIError(t *testing.T, err error, code int, substr string) {
	t.Helper()

	if !isAPIError(err, code, substr) {
		t.Fatalf("err = %v, want %d containing %q", err, code, substr)
	}
}

func isAPIError(err error, code int, substr string) bool {
	var apiErr *googleapi.Error

	return errors.As(err, &apiErr) && apiErr.Code == code && strings.Contains(apiErr.Message, substr)
}

func jobWith(taskCount, parallelism int64, images ...string) *run.GoogleCloudRunV2Job {
	var cs []*run.GoogleCloudRunV2Container
	for _, img := range images {
		cs = append(cs, &run.GoogleCloudRunV2Container{Name: "main", Image: img})
	}

	return &run.GoogleCloudRunV2Job{Template: &run.GoogleCloudRunV2ExecutionTemplate{
		TaskCount: taskCount, Parallelism: parallelism,
		Template: &run.GoogleCloudRunV2TaskTemplate{Containers: cs},
	}}
}

func TestSDKInputValidation(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	jobs, svcs := svc.Projects.Locations.Jobs, svc.Projects.Locations.Services

	_, err := svcs.Create(parent, sdkService()).ServiceId("Bad_Name").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "serviceId")

	_, err = svcs.Create(parent, sdkService()).ServiceId("a" + strings.Repeat("b", 49)).Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "49 characters")

	empty := sdkService()
	empty.Template.Containers = nil
	_, err = svcs.Create(parent, empty).ServiceId("empty").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "at least one container")

	noImage := sdkService()
	noImage.Template.Containers = []*run.GoogleCloudRunV2Container{{Name: "x"}}
	_, err = svcs.Create(parent, noImage).ServiceId("noimage").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "image")

	_, err = jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("Bad").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "jobId")

	_, err = jobs.Create(parent, jobWith(-1, 0, "busybox")).JobId("neg").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "taskCount")

	_, err = jobs.Create(parent, jobWith(1, -1, "busybox")).JobId("neg").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "parallelism")

	_, err = jobs.Create(parent, jobWith(1, 0)).JobId("neg").Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "at least one container")

	// Nothing above was persisted.
	list, err := jobs.List(parent).Context(ctx).Do()
	if err != nil || len(list.Jobs) != 0 {
		t.Fatalf("jobs after rejected creates = %v err=%v", list, err)
	}
}

func TestSDKValidateOnly(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	jobs, svcs := svc.Projects.Locations.Jobs, svc.Projects.Locations.Services

	if _, err := svcs.Create(parent, sdkService()).ServiceId("vsvc").ValidateOnly(true).Context(ctx).Do(); err != nil {
		t.Fatalf("service validateOnly create: %v", err)
	}

	_, err := svcs.Get(parent + "/services/vsvc").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "vsvc")

	if _, err := jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("vjob").ValidateOnly(true).Context(ctx).Do(); err != nil {
		t.Fatalf("job validateOnly create: %v", err)
	}

	_, err = jobs.Get(parent + "/jobs/vjob").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "vjob")

	// validateOnly update and delete leave the real job untouched.
	if _, err := jobs.Create(parent, jobWith(2, 0, "busybox")).JobId("real").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := jobs.Patch(parent+"/jobs/real", jobWith(5, 0, "busybox")).ValidateOnly(true).Context(ctx).Do(); err != nil {
		t.Fatalf("validateOnly patch: %v", err)
	}

	if _, err := jobs.Delete(parent + "/jobs/real").ValidateOnly(true).Context(ctx).Do(); err != nil {
		t.Fatalf("validateOnly delete: %v", err)
	}

	got, err := jobs.Get(parent + "/jobs/real").Context(ctx).Do()
	if err != nil || got.Template.TaskCount != 2 || got.Generation != 1 {
		t.Fatalf("job after validateOnly patch/delete = %+v err=%v", got, err)
	}

	_, err = jobs.Delete(parent + "/jobs/nope").ValidateOnly(true).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "nope")
}

func TestSDKRunOverridesTasksCancelDelete(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	jobs := svc.Projects.Locations.Jobs

	j := jobWith(2, 0, "busybox")
	j.Template.Template.Timeout = "600s"
	j.Template.Template.Containers[0].Args = []string{"old"}
	j.Template.Template.Containers[0].Env = []*run.GoogleCloudRunV2EnvVar{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}}

	if _, err := jobs.Create(parent, j).JobId("batch").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	// validateOnly run creates nothing.
	if _, err := jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{ValidateOnly: true}).Context(ctx).Do(); err != nil {
		t.Fatalf("validateOnly run: %v", err)
	}

	execs, err := jobs.Executions.List(parent + "/jobs/batch").Context(ctx).Do()
	if err != nil || len(execs.Executions) != 0 {
		t.Fatalf("executions after validateOnly run = %v err=%v", execs, err)
	}

	// An override of an unknown container is rejected.
	_, err = jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{Overrides: &run.GoogleCloudRunV2Overrides{
		ContainerOverrides: []*run.GoogleCloudRunV2ContainerOverride{{Name: "ghost"}},
	}}).Context(ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "ghost")

	op, err := jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{Overrides: &run.GoogleCloudRunV2Overrides{
		TaskCount: 3,
		Timeout:   "10s",
		ContainerOverrides: []*run.GoogleCloudRunV2ContainerOverride{{
			Name: "main", Args: []string{"new", "args"}, Env: []*run.GoogleCloudRunV2EnvVar{{Name: "B", Value: "9"}, {Name: "C", Value: "3"}},
		}},
	}}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("run with overrides: %v", err)
	}

	if len(op.Metadata) == 0 {
		t.Error("operation metadata is empty")
	}

	execs, err = jobs.Executions.List(parent + "/jobs/batch").Context(ctx).Do()
	if err != nil || len(execs.Executions) != 1 {
		t.Fatalf("executions = %v err=%v", execs, err)
	}

	e := execs.Executions[0]
	c := e.Template.Containers[0]

	if e.TaskCount != 3 || e.Template.Timeout != "10s" || strings.Join(c.Args, ",") != "new,args" {
		t.Fatalf("execution = taskCount %d timeout %q args %v", e.TaskCount, e.Template.Timeout, c.Args)
	}

	env := map[string]string{}
	for _, v := range c.Env {
		env[v.Name] = v.Value
	}

	if len(env) != 3 || env["A"] != "1" || env["B"] != "9" || env["C"] != "3" {
		t.Fatalf("env = %v, want A=1 B=9 C=3 merged", env)
	}

	// The job itself is untouched by a run's overrides.
	got, _ := jobs.Get(parent + "/jobs/batch").Context(ctx).Do()
	if got.Template.TaskCount != 2 || got.Template.Template.Timeout != "600s" {
		t.Fatalf("job mutated by overrides: %+v", got.Template)
	}

	tasks, err := jobs.Executions.Tasks.List(e.Name).Context(ctx).Do()
	if err != nil || len(tasks.Tasks) != 3 {
		t.Fatalf("tasks = %v err=%v", tasks, err)
	}

	tk := tasks.Tasks[1]
	if tk.Index != 1 || tk.Job != parent+"/jobs/batch" || tk.Execution != e.Name || !strings.HasSuffix(tk.Name, "/tasks/"+lastSeg(e.Name)+"-1") ||
		tk.CompletionTime == "" || len(tk.Conditions) != 1 || tk.Conditions[0].State != "CONDITION_SUCCEEDED" {
		t.Fatalf("task = %+v", tk)
	}

	one, err := jobs.Executions.Tasks.Get(tk.Name).Context(ctx).Do()
	if err != nil || one.Name != tk.Name {
		t.Fatalf("task get = %+v err=%v", one, err)
	}

	_, err = jobs.Executions.Tasks.Get(e.Name + "/tasks/" + lastSeg(e.Name) + "-9").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "not found")

	// Cancelling a finished execution leaves its outcome intact.
	if _, err := jobs.Executions.Cancel(e.Name, &run.GoogleCloudRunV2CancelExecutionRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	after, _ := jobs.Executions.Get(e.Name).Context(ctx).Do()
	if after.SucceededCount != 3 || after.CancelledCount != 0 {
		t.Fatalf("finished execution changed by cancel: %+v", after)
	}

	_, err = jobs.Executions.Cancel(parent+"/jobs/batch/executions/missing", &run.GoogleCloudRunV2CancelExecutionRequest{}).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "missing")

	if _, err := jobs.Executions.Delete(e.Name).Context(ctx).Do(); err != nil {
		t.Fatalf("execution delete: %v", err)
	}

	_, err = jobs.Executions.Get(e.Name).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "not found")
}

func lastSeg(s string) string { return s[strings.LastIndex(s, "/")+1:] }

func TestResourceUIDsAreUUID4(t *testing.T) {
	uuid4 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	check := func(kind, uid string) {
		t.Helper()

		if !uuid4.MatchString(uid) {
			t.Errorf("%s uid = %q, want RFC 4122 UUID4", kind, uid)
		}
	}

	svc := newRun(t, nil)
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId("uid-svc").Context(ctx).Do(); err != nil {
		t.Fatalf("create service: %v", err)
	}

	gotSvc, err := svc.Projects.Locations.Services.Get(parent + "/services/uid-svc").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get service: %v", err)
	}

	check("service", gotSvc.Uid)

	hash, _, _ := strings.Cut(strings.TrimPrefix(gotSvc.Uri, "https://uid-svc-"), ".")
	if strings.Contains(hash, "-") || len(hash) != 10 {
		t.Errorf("service uri hash = %q (uri %q), want 10 hex chars without hyphen", hash, gotSvc.Uri)
	}

	revs, err := svc.Projects.Locations.Services.Revisions.List(parent + "/services/uid-svc").Context(ctx).Do()
	if err != nil || len(revs.Revisions) != 1 {
		t.Fatalf("list revisions: %v %+v", err, revs)
	}

	check("revision", revs.Revisions[0].Uid)

	if _, err := svc.Projects.Locations.Jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("uid-job").Context(ctx).Do(); err != nil {
		t.Fatalf("create job: %v", err)
	}

	gotJob, err := svc.Projects.Locations.Jobs.Get(parent + "/jobs/uid-job").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get job: %v", err)
	}

	check("job", gotJob.Uid)

	runOp, err := svc.Projects.Locations.Jobs.Run(parent+"/jobs/uid-job", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("run job: %v", err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, runOp, &exec)

	check("execution", exec.Uid)

	tasks, err := svc.Projects.Locations.Jobs.Executions.Tasks.List(exec.Name).Context(ctx).Do()
	if err != nil || len(tasks.Tasks) != 1 {
		t.Fatalf("list tasks: %v %+v", err, tasks)
	}

	check("task", tasks.Tasks[0].Uid)
}

// TestSDKRunOverridesValidated holds jobs.run overrides to the rules jobs.create
// applies to the same fields.
func TestSDKRunOverridesValidated(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	jobs := svc.Projects.Locations.Jobs

	if _, err := jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("ov").Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	env := func(names ...string) []*run.GoogleCloudRunV2ContainerOverride {
		co := &run.GoogleCloudRunV2ContainerOverride{}
		for _, n := range names {
			co.Env = append(co.Env, &run.GoogleCloudRunV2EnvVar{Name: n, Value: "h"})
		}

		return []*run.GoogleCloudRunV2ContainerOverride{co}
	}

	for name, tc := range map[string]struct {
		overrides *run.GoogleCloudRunV2Overrides
		want      string // "" accepts the run
	}{
		"not a duration": {&run.GoogleCloudRunV2Overrides{Timeout: "banana"}, "overrides.timeout: \"banana\""},
		"minutes":        {&run.GoogleCloudRunV2Overrides{Timeout: "1m30s"}, "overrides.timeout: \"1m30s\""},
		"milliseconds":   {&run.GoogleCloudRunV2Overrides{Timeout: "500ms"}, "overrides.timeout: \"500ms\""},
		"over 168 hours": {&run.GoogleCloudRunV2Overrides{Timeout: "604801s"}, "at most 604800s"},
		"reserved env":   {&run.GoogleCloudRunV2Overrides{ContainerOverrides: env("OK", "CLOUD_RUN_JOB")}, "CLOUD_RUN_JOB"},
		"fractional":     {&run.GoogleCloudRunV2Overrides{Timeout: "3.5s"}, ""},
		"longest":        {&run.GoogleCloudRunV2Overrides{Timeout: "604800s"}, ""},
		"service env":    {&run.GoogleCloudRunV2Overrides{ContainerOverrides: env("PORT")}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := jobs.Run(parent+"/jobs/ov", &run.GoogleCloudRunV2RunJobRequest{Overrides: tc.overrides}).Context(ctx).Do()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("run: %v", err)
				}

				return
			}

			wantInvalidArgument(t, err, tc.want)
		})
	}
}

func wantInvalidArgument(t *testing.T, err error, want string) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest || !strings.Contains(gerr.Body, "INVALID_ARGUMENT") ||
		!strings.Contains(gerr.Message, want) {
		t.Fatalf("error = %v, want 400 INVALID_ARGUMENT containing %q", err, want)
	}
}

// TestSDKContainerPortNumber covers a port that names only its protocol, which
// listens on 8080, against an explicit 0, which is not a port.
func TestSDKContainerPortNumber(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	svcs := svc.Projects.Locations.Services

	in := sdkService()
	in.Template.Containers[0].Ports = []*run.GoogleCloudRunV2ContainerPort{{Name: "h2c"}}

	if _, err := svcs.Create(parent, in).ServiceId("h2c").Context(ctx).Do(); err != nil {
		t.Fatalf("create with a protocol only: %v", err)
	}

	got, err := svcs.Get(parent + "/services/h2c").Context(ctx).Do()
	if err != nil || len(got.Template.Containers[0].Ports) != 1 || got.Template.Containers[0].Ports[0].ContainerPort != 8080 {
		t.Fatalf("ports = %+v, %v; want 8080", got, err)
	}

	in.Template.Containers[0].Ports[0].ForceSendFields = []string{"ContainerPort"}
	_, err = svcs.Create(parent, in).ServiceId("zero").Context(ctx).Do()
	wantInvalidArgument(t, err, "containerPort: 0")
}

// TestSDKResourcesAreScopedToProjectAndLocation covers one service id and one
// job id used in three scopes: each is its own resource.
func TestSDKResourcesAreScopedToProjectAndLocation(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	svcs, jobs := svc.Projects.Locations.Services, svc.Projects.Locations.Jobs

	const (
		europe  = "projects/" + project + "/locations/europe-west1"
		other   = "projects/other/locations/" + location
		nowhere = "projects/other/locations/asia-east1"
	)

	for _, at := range []string{parent, europe, other} {
		in := sdkService()
		in.Template.Containers[0].Image = at

		if _, err := svcs.Create(at, in).ServiceId("web").Context(ctx).Do(); err != nil {
			t.Fatalf("create service in %s: %v", at, err)
		}

		if _, err := jobs.Create(at, jobWith(1, 0, at)).JobId("batch").Context(ctx).Do(); err != nil {
			t.Fatalf("create job in %s: %v", at, err)
		}
	}

	_, err := svcs.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do()
	wantAPIError(t, err, http.StatusConflict, "already exists")

	// A scope that holds neither finds, changes and deletes nothing.
	_, err = svcs.Get(nowhere + "/services/web").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "web")
	_, err = svcs.Patch(nowhere+"/services/web", sdkService()).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "web")
	_, err = svcs.Delete(nowhere + "/services/web").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "web")
	_, err = svcs.GetIamPolicy(nowhere + "/services/web").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "web")
	_, err = jobs.Get(nowhere + "/jobs/batch").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "batch")
	_, err = jobs.Patch(nowhere+"/jobs/batch", jobWith(1, 0, "x")).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "batch")
	_, err = jobs.Run(nowhere+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "batch")
	_, err = jobs.Delete(nowhere + "/jobs/batch").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "batch")

	if list, err := svcs.List(nowhere).Context(ctx).Do(); err != nil || len(list.Services) != 0 {
		t.Fatalf("services of an empty scope = %+v, %v", list, err)
	}

	for _, at := range []string{parent, europe, other} {
		if list, err := svcs.List(at).Context(ctx).Do(); err != nil || len(list.Services) != 1 ||
			list.Services[0].Name != at+"/services/web" {
			t.Fatalf("services in %s = %+v, %v", at, list, err)
		}
	}

	all, err := jobs.List("projects/" + project + "/locations/-").Context(ctx).Do()
	if err != nil || len(all.Jobs) != 2 || all.Jobs[0].Name != europe+"/jobs/batch" || all.Jobs[1].Name != parent+"/jobs/batch" {
		t.Fatalf("jobs across locations = %+v, %v", all, err)
	}

	runOp, err := jobs.Run(europe+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, runOp, &exec)

	if exec.Template.Containers[0].Image != europe {
		t.Fatalf("ran the job of another scope: %+v", exec.Template.Containers[0])
	}

	_, err = jobs.Executions.Get(parent + "/jobs/batch/executions/" + lastSeg(exec.Name)).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "execution")

	// Deleting one leaves its namesakes, their revisions and executions.
	if _, err := svcs.Delete(parent + "/services/web").Context(ctx).Do(); err != nil {
		t.Fatalf("delete service: %v", err)
	}

	if _, err := jobs.Delete(parent + "/jobs/batch").Context(ctx).Do(); err != nil {
		t.Fatalf("delete job: %v", err)
	}

	for _, at := range []string{europe, other} {
		got, err := svcs.Get(at + "/services/web").Context(ctx).Do()
		if err != nil || got.Template.Containers[0].Image != at {
			t.Fatalf("service in %s = %+v, %v", at, got, err)
		}

		revs, err := svcs.Revisions.List(at + "/services/web").Context(ctx).Do()
		if err != nil || len(revs.Revisions) != 1 || revs.Revisions[0].Containers[0].Image != at {
			t.Fatalf("revisions in %s = %+v, %v", at, revs, err)
		}

		if job, err := jobs.Get(at + "/jobs/batch").Context(ctx).Do(); err != nil ||
			job.Template.Template.Containers[0].Image != at {
			t.Fatalf("job in %s = %+v, %v", at, job, err)
		}
	}

	if execs, err := jobs.Executions.List(europe + "/jobs/batch").Context(ctx).Do(); err != nil || len(execs.Executions) != 1 {
		t.Fatalf("executions = %+v, %v", execs, err)
	}
}

func TestSDKWildcardParentLists(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	svcs, jobs := svc.Projects.Locations.Services, svc.Projects.Locations.Jobs

	const (
		europe = "projects/" + project + "/locations/europe-west1"
		other  = "projects/other/locations/" + location
	)

	for _, at := range []string{parent, europe, other} {
		if _, err := svcs.Create(at, sdkService()).ServiceId("web").Context(ctx).Do(); err != nil {
			t.Fatalf("create service in %s: %v", at, err)
		}

		if _, err := jobs.Create(at, jobWith(2, 0, "busybox")).JobId("batch").Context(ctx).Do(); err != nil {
			t.Fatalf("create job in %s: %v", at, err)
		}

		if _, err := jobs.Run(at+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do(); err != nil {
			t.Fatalf("run job in %s: %v", at, err)
		}
	}

	revs, err := svcs.Revisions.List(parent + "/services/-").Context(ctx).Do()
	if err != nil || len(revs.Revisions) != 1 || !strings.HasPrefix(revs.Revisions[0].Name, parent+"/services/web/revisions/") {
		t.Fatalf("revisions services/- = %+v, err=%v", revs, err)
	}

	revsAll, err := svcs.Revisions.List("projects/" + project + "/locations/-/services/-").Context(ctx).Do()
	if err != nil || len(revsAll.Revisions) != 2 || strings.Contains(revsAll.Revisions[0].Name, "locations/-") {
		t.Fatalf("revisions locations/-/services/- = %+v, err=%v", revsAll, err)
	}

	execs, err := jobs.Executions.List(parent + "/jobs/-").Context(ctx).Do()
	if err != nil || len(execs.Executions) != 1 || !strings.HasPrefix(execs.Executions[0].Name, parent+"/jobs/batch/executions/") {
		t.Fatalf("executions jobs/- = %+v, err=%v", execs, err)
	}

	execsAll, err := jobs.Executions.List("projects/" + project + "/locations/-/jobs/-").Context(ctx).Do()
	if err != nil || len(execsAll.Executions) != 2 || strings.Contains(execsAll.Executions[0].Name, "locations/-") {
		t.Fatalf("executions locations/-/jobs/- = %+v, err=%v", execsAll, err)
	}

	tasks, err := jobs.Executions.Tasks.List(parent + "/jobs/batch/executions/-").Context(ctx).Do()
	if err != nil || len(tasks.Tasks) != 2 || !strings.HasPrefix(tasks.Tasks[0].Name, parent+"/jobs/batch/executions/") {
		t.Fatalf("tasks executions/- = %+v, err=%v", tasks, err)
	}

	tasksAll, err := jobs.Executions.Tasks.List("projects/" + project + "/locations/-/jobs/-/executions/-").Context(ctx).Do()
	if err != nil || len(tasksAll.Tasks) != 4 || strings.Contains(tasksAll.Tasks[0].Name, "locations/-") {
		t.Fatalf("tasks locations/-/jobs/-/executions/- = %+v, err=%v", tasksAll, err)
	}

	_, err = jobs.Executions.Tasks.List(parent + "/jobs/missing/executions/-").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "missing")

	_, err = svcs.Revisions.List(parent + "/services/missing").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "missing")

	_, err = jobs.Executions.List(parent + "/jobs/missing").Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "missing")
}

func TestSDKLabelsAndAnnotationsValidation(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	svcs, jobs := svc.Projects.Locations.Services, svc.Projects.Locations.Jobs

	badSvc := sdkService()
	badSvc.Labels = map[string]string{"run.googleapis.com/x": "y"}
	_, err := svcs.Create(parent, badSvc).ServiceId("bad-lbl").Context(ctx).Do()
	wantInvalidArgument(t, err, "reserved namespace")

	badSvc.Labels = map[string]string{"BAD KEY!": "UPPER case!"}
	_, err = svcs.Create(parent, badSvc).ServiceId("bad-fmt").Context(ctx).Do()
	wantInvalidArgument(t, err, "invalid label key")

	badSvc.Labels = nil
	badSvc.Annotations = map[string]string{"serving.knative.dev/x": "y"}
	_, err = svcs.Create(parent, badSvc).ServiceId("bad-ann").Context(ctx).Do()
	wantInvalidArgument(t, err, "reserved namespace")

	goodSvc := sdkService()
	goodSvc.Labels = map[string]string{"env": "prod"}
	goodSvc.Annotations = map[string]string{"example.com/owner": "team-a"}
	if _, err := svcs.Create(parent, goodSvc).ServiceId("good-svc").Context(ctx).Do(); err != nil {
		t.Fatalf("create valid service: %v", err)
	}

	goodSvc.Template.Annotations = map[string]string{"autoscaling.knative.dev/maxScale": "10"}
	_, err = svcs.Patch(parent+"/services/good-svc", goodSvc).Context(ctx).Do()
	wantInvalidArgument(t, err, "reserved namespace")

	badJob := jobWith(1, 0, "busybox")
	badJob.Labels = map[string]string{"cloud.googleapis.com/location": "us-central1"}
	_, err = jobs.Create(parent, badJob).JobId("bad-job").Context(ctx).Do()
	wantInvalidArgument(t, err, "reserved namespace")
}

func TestSDKServiceDescriptionLimit(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	svcs := svc.Projects.Locations.Services

	in := sdkService()
	in.Description = strings.Repeat("d", 513)
	_, err := svcs.Create(parent, in).ServiceId("long-desc").Context(ctx).Do()
	wantInvalidArgument(t, err, "512")

	in.Description = strings.Repeat("d", 512)
	if _, err := svcs.Create(parent, in).ServiceId("ok-desc").Context(ctx).Do(); err != nil {
		t.Fatalf("create with 512-char description: %v", err)
	}

	in.Description = strings.Repeat("d", 513)
	_, err = svcs.Patch(parent+"/services/ok-desc", in).Context(ctx).Do()
	wantInvalidArgument(t, err, "512")
}

func TestSDKChildOpsRequireMatchingParent(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	svcs, jobs := svc.Projects.Locations.Services, svc.Projects.Locations.Jobs

	op, err := svcs.Create(parent, sdkService()).ServiceId("svc-a").Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var created run.GoogleCloudRunV2Service
	decodeOpResponse(t, op, &created)

	revID := lastSeg(created.LatestReadyRevision)
	if _, err := svcs.Revisions.Get(parent + "/services/no-such-svc/revisions/" + revID).Context(ctx).Do(); err == nil {
		t.Fatal("expected 404 getting revision through wrong service")
	}

	_, err = svcs.Revisions.Delete(parent + "/services/no-such-svc/revisions/" + revID).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, revID)

	if _, err := svcs.Revisions.Get(created.LatestReadyRevision).Context(ctx).Do(); err != nil {
		t.Fatalf("revision vanished after wrong-parent delete: %v", err)
	}

	if _, err := jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("job-a").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	runOp, err := jobs.Run(parent+"/jobs/job-a", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, runOp, &exec)

	execID := lastSeg(exec.Name)
	wrongExec := parent + "/jobs/no-such-job/executions/" + execID

	_, err = jobs.Executions.Get(wrongExec).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, execID)

	_, err = jobs.Executions.Cancel(wrongExec, &run.GoogleCloudRunV2CancelExecutionRequest{}).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, execID)

	_, err = jobs.Executions.Delete(wrongExec).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, execID)

	if _, err := jobs.Executions.Get(exec.Name).Context(ctx).Do(); err != nil {
		t.Fatalf("execution vanished after wrong-parent delete: %v", err)
	}
}

func TestSDKJobPatchAllowMissing(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	jobs := svc.Projects.Locations.Jobs
	name := parent + "/jobs/allow-missing-job"

	_, err := jobs.Patch(name, jobWith(1, 0, "busybox")).Context(ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "allow-missing-job")

	op, err := jobs.Patch(name, jobWith(2, 0, "busybox")).AllowMissing(true).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Patch with allowMissing=true: %v", err)
	}

	var created run.GoogleCloudRunV2Job
	decodeOpResponse(t, op, &created)

	if created.Name != name || created.Generation != 1 || created.Template.TaskCount != 2 {
		t.Fatalf("created job = %+v", created)
	}

	got, err := jobs.Get(name).Context(ctx).Do()
	if err != nil || got.Generation != 1 || got.Template.TaskCount != 2 {
		t.Fatalf("get after allowMissing patch = %+v, err=%v", got, err)
	}

	if _, err := jobs.Patch(name, jobWith(3, 0, "busybox")).AllowMissing(true).Context(ctx).Do(); err != nil {
		t.Fatalf("second Patch with allowMissing=true: %v", err)
	}

	got, err = jobs.Get(name).Context(ctx).Do()
	if err != nil || got.Generation != 2 || got.Template.TaskCount != 3 {
		t.Fatalf("get after update = %+v, err=%v", got, err)
	}
}

// TestSDKChildEtagPreconditions pins GCP-134: a stale etag fails an execution
// cancel, an execution delete and a revision delete with 409 ABORTED and changes
// nothing; the current etag is accepted.
func TestSDKChildEtagPreconditions(t *testing.T) {
	svc := newRun(t, nil)
	ctx := context.Background()
	execs, revs := svc.Projects.Locations.Jobs.Executions, svc.Projects.Locations.Services.Revisions

	if _, err := svc.Projects.Locations.Jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("etag-job").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	op, err := svc.Projects.Locations.Jobs.Run(parent+"/jobs/etag-job", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, op, &exec)

	_, err = execs.Cancel(exec.Name, &run.GoogleCloudRunV2CancelExecutionRequest{Etag: "stale"}).Context(ctx).Do()
	wantAborted(t, err)

	_, err = execs.Cancel(exec.Name, &run.GoogleCloudRunV2CancelExecutionRequest{Etag: "stale", ValidateOnly: true}).Context(ctx).Do()
	wantAborted(t, err)

	_, err = execs.Delete(exec.Name).Etag("stale").Context(ctx).Do()
	wantAborted(t, err)

	got, err := execs.Get(exec.Name).Context(ctx).Do()
	if err != nil || got.Etag == "" || got.Etag != exec.Etag {
		t.Fatalf("execution after stale calls = %+v err=%v, want etag %q", got, err, exec.Etag)
	}

	if _, err = execs.Cancel(exec.Name, &run.GoogleCloudRunV2CancelExecutionRequest{Etag: got.Etag}).Context(ctx).Do(); err != nil {
		t.Fatalf("cancel with the current etag: %v", err)
	}

	if _, err = execs.Delete(exec.Name).Etag(got.Etag).Context(ctx).Do(); err != nil {
		t.Fatalf("delete with the current etag: %v", err)
	}

	old := createTwoRevisions(t, svc, "etag-svc")

	_, err = revs.Delete(old.Name).Etag("stale").Context(ctx).Do()
	wantAborted(t, err)

	_, err = revs.Delete(old.Name).Etag("stale").ValidateOnly(true).Context(ctx).Do()
	wantAborted(t, err)

	if _, err = revs.Delete(old.Name).Etag(old.Etag).ValidateOnly(true).Context(ctx).Do(); err != nil {
		t.Fatalf("validateOnly delete with the current etag: %v", err)
	}

	if _, err = revs.Delete(old.Name).Etag(old.Etag).Context(ctx).Do(); err != nil {
		t.Fatalf("delete revision with the current etag: %v", err)
	}
}

func wantAborted(t *testing.T, err error) {
	t.Helper()
	wantAPIError(t, err, http.StatusConflict, "etag")

	if !strings.Contains(err.(*googleapi.Error).Body, `"ABORTED"`) { //nolint:errorlint // wantAPIError checked the type
		t.Fatalf("err = %v, want status ABORTED", err)
	}
}

// createTwoRevisions deploys a service twice and returns its first revision,
// which is deletable because it no longer serves traffic.
func createTwoRevisions(t *testing.T, svc *run.Service, id string) *run.GoogleCloudRunV2Revision {
	t.Helper()

	ctx := context.Background()
	svcs := svc.Projects.Locations.Services

	op, err := svcs.Create(parent, sdkService()).ServiceId(id).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var created run.GoogleCloudRunV2Service
	decodeOpResponse(t, op, &created)

	next := sdkService()
	next.Template.Containers[0].Image = "gcr.io/demo/next:v2"

	if _, err = svcs.Patch(parent+"/services/"+id, next).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	rev, err := svcs.Revisions.Get(created.LatestReadyRevision).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	return rev
}

// rawCall sends a request the typed SDK cannot build and returns the status and body.
func rawCall(t *testing.T, method, url, body string) (status int, respBody string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(b)
}

// TestUnknownBodyFieldsRejected pins GCP-136: a body field the API does not
// define is a 400 that names it and where it sits, and nothing is stored.
func TestUnknownBodyFieldsRejected(t *testing.T) {
	svc, url := newRunWithURL(t)
	ctx := context.Background()
	base := url + "/v2/" + parent

	if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId("web").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.Locations.Jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("batch").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	op, err := svc.Projects.Locations.Jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, op, &exec)

	tests := []struct {
		name, method, path, body string
		want                     []string
	}{
		{
			"service create", http.MethodPost, "/services?serviceId=bad",
			`{"bogusField":1,"template":{"timeoutt":"5s","containers":[{"image":"i"}]}}`,
			[]string{`Unknown name \"bogusField\" at 'service': Cannot find field.`, `Unknown name \"timeoutt\" at 'service.template'`},
		},
		{
			"service patch", http.MethodPatch, "/services/web",
			`{"template":{"vpcAccess":{"networkInterfaces":[{"netwrk":"n"}]},"containers":[{"image":"i"}]}}`,
			[]string{`Unknown name \"netwrk\" at 'service.template.vpc_access.network_interfaces[0]'`},
		},
		{
			"field names are case sensitive", http.MethodPost, "/services?serviceId=bad",
			`{"Description":"d","template":{"containers":[{"image":"i"}]}}`, []string{`Unknown name \"Description\" at 'service'`},
		},
		{
			"job create", http.MethodPost, "/jobs?jobId=bad",
			`{"template":{"template":{"containers":[{"image":"i"},{"imag":"x"}]}}}`,
			[]string{`Unknown name \"imag\" at 'job.template.template.containers[1]'`},
		},
		{
			"job patch", http.MethodPatch, "/jobs/batch",
			`{"taskCount":2,"template":{"template":{"containers":[{"image":"i"}]}}}`, []string{`Unknown name \"taskCount\" at 'job'`},
		},
		{
			"job run", http.MethodPost, "/jobs/batch:run", `{"override":{},"overrides":{"tasks":2}}`,
			[]string{`Unknown name \"override\": Cannot find field.`, `Unknown name \"tasks\" at 'overrides'`},
		},
		{
			"execution cancel", http.MethodPost, "/jobs/batch/executions/" + lastSeg(exec.Name) + ":cancel", `{"force":true}`,
			[]string{`Unknown name \"force\": Cannot find field.`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := rawCall(t, tt.method, base+tt.path, tt.body)
			if code != http.StatusBadRequest || !strings.Contains(body, `"status":"INVALID_ARGUMENT"`) {
				t.Fatalf("got %d %s, want 400 INVALID_ARGUMENT", code, body)
			}

			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("body %s does not contain %s", body, want)
				}
			}
		})
	}

	for _, missing := range []string{"/services/bad", "/jobs/bad"} {
		if code, body := rawCall(t, http.MethodGet, base+missing, ""); code != http.StatusNotFound {
			t.Errorf("GET %s after a rejected create = %d %s, want 404", missing, code, body)
		}
	}
}

// TestKnownBodyFieldsAccepted keeps the unknown field check from rejecting what
// Google accepts: fields the emulator does not store, the proto (snake case)
// spelling of a name, map keys, and the resource name that the GAPIC client
// repeats in a custom method's body.
func TestKnownBodyFieldsAccepted(t *testing.T) {
	svc, url := newRunWithURL(t)
	base := url + "/v2/" + parent

	code, body := rawCall(t, http.MethodPost, base+"/services?serviceId=ok", `{"iapEnabled":false,"labels":{"any-key":"v"},
		"template":{"service_account":"sa@p.iam.gserviceaccount.com","volumes":[{"name":"v","emptyDir":{"medium":"MEMORY"}}],
		"containers":[{"image":"i","startup_probe":{"tcpSocket":{"port":8080}},"volumeMounts":[{"name":"v","mountPath":"/v"}],
		"resources":{"limits":{"cpu":"1"}}}]}}`)
	if code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	got, err := svc.Projects.Locations.Services.Get(parent + "/services/ok").Context(context.Background()).Do()
	if err != nil || got.Template.ServiceAccount != "sa@p.iam.gserviceaccount.com" {
		t.Fatalf("service = %+v err=%v, want the snake case service_account stored", got, err)
	}

	if code, body = rawCall(t, http.MethodPost, base+"/jobs?jobId=ok",
		`{"template":{"task_count":3,"template":{"containers":[{"image":"i"}]}}}`); code != http.StatusOK {
		t.Fatalf("job create = %d %s", code, body)
	}

	if code, body = rawCall(t, http.MethodPost, base+"/jobs/ok:run",
		`{"name":"`+parent+`/jobs/ok","overrides":{"containerOverrides":[{"clearArgs":true}]}}`); code != http.StatusOK ||
		!strings.Contains(body, `"taskCount":3`) {
		t.Fatalf("run = %d %s, want 200 with 3 tasks", code, body)
	}
}

// TestContainerBuildConfig pins GCP-136: a container's buildConfig, which the
// SDK in go.mod does not have yet, is accepted in a service and in a job, and an
// unknown name anywhere inside it is still a 400 that names it.
func TestContainerBuildConfig(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent

	const container = "containers[0].build_config"

	parents := []struct{ name, path, body, at string }{
		{"service", "/services?serviceId=", `{"template":{"containers":[{"image":"i","buildConfig":%s}]}}`, "service.template."},
		{"job", "/jobs?jobId=", `{"template":{"template":{"containers":[{"image":"i","buildConfig":%s}]}}}`, "job.template.template."},
	}

	accepted := map[string]string{
		"buildpacks": `{"serviceAccount":"projects/p/serviceAccounts/b@p.iam.gserviceaccount.com","tags":["t"],
			"workerConfiguration":{"cloudBuildWorkerConfiguration":{"machineType":"E2_HIGHCPU_8","workerPool":"w"}},
			"environmentVariables":[{"name":"A","value":"1"}],"imageRepositoryUri":"us-docker.pkg.dev/p/r",
			"buildpacksBuild":{"buildBaseImageUri":"b","cacheImageUri":"c","environmentVariables":{"ANY_KEY":"v"}}}`,
		"docker":     `{"dockerBuild":{}}`,
		"snake-case": `{"worker_configuration":{"cloud_build_worker_configuration":{"machine_type":"E2_HIGHCPU_8"}}}`,
	}

	rejected := []struct{ config, key, at string }{
		{`{"image":"x"}`, "image", ""},
		{`{"workerConfiguration":{"pool":"x"}}`, "pool", ".worker_configuration"},
		{
			`{"workerConfiguration":{"cloudBuildWorkerConfiguration":{"machine":"x"}}}`, "machine",
			".worker_configuration.cloud_build_worker_configuration",
		},
		{`{"dockerBuild":{"dockerfile":"x"}}`, "dockerfile", ".docker_build"},
		{`{"buildpacksBuild":{"builder":"x"}}`, "builder", ".buildpacks_build"},
		{`{"environmentVariables":[{"key":"x"}]}`, "key", ".environment_variables[0]"},
	}

	for _, p := range parents {
		for id, config := range accepted {
			if code, body := rawCall(t, http.MethodPost, base+p.path+id, fmt.Sprintf(p.body, config)); code != http.StatusOK {
				t.Errorf("%s with a %s buildConfig = %d %s, want 200", p.name, id, code, body)
			}
		}

		for _, r := range rejected {
			want := fmt.Sprintf(`Unknown name \"%s\" at '%s': Cannot find field.`, r.key, p.at+container+r.at)

			code, body := rawCall(t, http.MethodPost, base+p.path+"bad", fmt.Sprintf(p.body, r.config))
			if code != http.StatusBadRequest || !strings.Contains(body, want) {
				t.Errorf("%s with buildConfig %s = %d %s, want 400 with %s", p.name, r.config, code, body, want)
			}
		}
	}
}

// TestListPageParameters pins GCP-148: a list call rejects a page size that is
// no integer or is negative, and a page token that this list did not return.
func TestListPageParameters(t *testing.T) {
	svc, url := newRunWithURL(t)
	ctx := context.Background()
	base := url + "/v2/" + parent

	createTwoRevisions(t, svc, "web")

	if _, err := svc.Projects.Locations.Services.Create(parent, sdkService()).ServiceId("web-2").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.Locations.Jobs.Create(parent, jobWith(2, 0, "busybox")).JobId("batch").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	op, err := svc.Projects.Locations.Jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, op, &exec)

	execs := "/jobs/batch/executions"
	first, err := svc.Projects.Locations.Services.List(parent).PageSize(1).Context(ctx).Do()

	if err != nil || first.NextPageToken == "" {
		t.Fatalf("first page = %+v err=%v, want a next page token", first, err)
	}

	for _, list := range []string{
		"/services", "/services/web/revisions", "/services/-/revisions", "/jobs", execs,
		execs + "/" + lastSeg(exec.Name) + "/tasks", execs + "/-/tasks", "/operations",
	} {
		bad := map[string]string{
			"pageToken=garbage": "page_token", "pageToken=1": "page_token", "pageSize=abc": "page_size",
			"pageSize=-1": "page_size", "pageSize=99999999999": "page_size",
		}
		if list != "/services" {
			bad["pageToken="+first.NextPageToken] = "page_token" // a token of another list
		}

		for query, field := range bad {
			code, body := rawCall(t, http.MethodGet, base+list+"?"+query, "")
			if code != http.StatusBadRequest || !strings.Contains(body, `"INVALID_ARGUMENT"`) || !strings.Contains(body, field) {
				t.Errorf("GET %s?%s = %d %.300s, want 400 INVALID_ARGUMENT naming %s", list, query, code, body, field)
			}
		}

		for _, query := range []string{"", "pageSize=0", "pageSize=1", "pageToken="} {
			if code, body := rawCall(t, http.MethodGet, base+list+"?"+query, ""); code != http.StatusOK {
				t.Errorf("GET %s?%s = %d %.300s, want 200", list, query, code, body)
			}
		}
	}

	second, err := svc.Projects.Locations.Services.List(parent).PageSize(5).PageToken(first.NextPageToken).Context(ctx).Do()
	if err != nil || len(second.Services) != 1 || second.Services[0].Name == first.Services[0].Name {
		t.Fatalf("second page = %+v err=%v, want the other service", second, err)
	}

	// A token stays valid when the list shrinks below the start of its page.
	for _, name := range []string{first.Services[0].Name, second.Services[0].Name} {
		if _, err := svc.Projects.Locations.Services.Delete(name).Context(ctx).Do(); err != nil {
			t.Fatal(err)
		}
	}

	past, err := svc.Projects.Locations.Services.List(parent).PageSize(1).PageToken(first.NextPageToken).Context(ctx).Do()
	if err != nil || len(past.Services) != 0 || past.NextPageToken != "" {
		t.Fatalf("page past the end = %+v err=%v, want an empty last page", past, err)
	}
}

// TestPathsOutsideTheAPIAre404 pins GCP-152: an extra, empty or misplaced path
// segment, or a verb the resource does not have, addresses no method, so the
// call is a 404 and does not act on the resource the path starts with.
func TestPathsOutsideTheAPIAre404(t *testing.T) {
	svc, url := newRunWithURL(t)
	ctx := context.Background()
	jobs := svc.Projects.Locations.Jobs
	rev := createTwoRevisions(t, svc, "web").Name

	if _, err := jobs.Create(parent, jobWith(1, 0, "busybox")).JobId("batch").Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	op, err := jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	var exec run.GoogleCloudRunV2Execution
	decodeOpResponse(t, op, &exec)

	service, job := parent+"/services/web", parent+"/jobs/batch"
	serving, runNS := "/apis/serving.knative.dev/v1/namespaces/"+project, "/apis/run.googleapis.com/v1/namespaces/"+project

	for _, call := range []struct{ method, path string }{
		{http.MethodGet, "/v2/" + service + "/bogus/x"},
		{http.MethodDelete, "/v2/" + service + "/bogus"},
		{http.MethodDelete, "/v2/" + service + "/"},
		{http.MethodDelete, "/v2/" + service + ":"},
		{http.MethodDelete, "/v2/" + service + "/executions/x"},
		{http.MethodDelete, "/v2/" + rev + "/bogus"},
		{http.MethodDelete, "/v2/" + rev + ":bogus"},
		{http.MethodDelete, "/v2/" + job + "/bogus"},
		{http.MethodDelete, "/v2/" + job + "/revisions/x"},
		{http.MethodPost, "/v2/" + job + ":run/bogus"},
		{http.MethodDelete, "/v2/" + exec.Name + "/bogus"},
		{http.MethodDelete, "/v2/" + exec.Name + "/bogus/x"},
		{http.MethodGet, "/v2/" + exec.Name + "/tasks/" + lastSeg(exec.Name) + "-0/bogus"},
		{http.MethodGet, "/v2/" + op.Name + "/bogus"},
		{http.MethodGet, "/v2/" + op.Name + "/"},
		{http.MethodGet, "/v2/" + op.Name + "//x"},
		{http.MethodDelete, serving + "/services/web:bogus"},
		{http.MethodDelete, serving + "/revisions/" + lastSeg(rev) + ":bogus"},
		{http.MethodDelete, serving + "/services/web/bogus"},
		{http.MethodPost, runNS + "/jobs/batch:bogus"},
		{http.MethodPost, runNS + "/executions/" + lastSeg(exec.Name) + ":run"},
	} {
		code, body := rawCall(t, call.method, url+call.path, "")
		if code != http.StatusNotFound || !strings.Contains(body, `"NOT_FOUND"`) {
			t.Errorf("%s %s = %d %.200s, want 404 NOT_FOUND", call.method, call.path, code, body)
		}
	}

	for _, name := range []string{service, rev, job, exec.Name, exec.Name + "/tasks/" + lastSeg(exec.Name) + "-0", op.Name} {
		if code, body := rawCall(t, http.MethodGet, url+"/v2/"+name, ""); code != http.StatusOK {
			t.Errorf("GET %s after the 404 calls = %d %.200s, want 200", name, code, body)
		}
	}

	if got, err := jobs.Get(job).Context(ctx).Do(); err != nil || got.ExecutionCount != 1 {
		t.Errorf("job = %+v err=%v, want still 1 execution", got, err)
	}
}
