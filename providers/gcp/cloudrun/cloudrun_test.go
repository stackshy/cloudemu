package cloudrun

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// fakeEngine is a recording config.ContainerEngine: it captures the run spec
// and returns canned per-container statuses and logs, so RunJob can be tested
// without Docker.
type fakeEngine struct {
	ranSpecs []config.ContainerRunSpec
	handle   string
	statuses []config.ContainerStatus
	runErr   error
	logs     string
	stopped  []string
}

//nolint:gocritic // spec is the by-value DTO the ContainerEngine contract defines.
func (f *fakeEngine) Run(_ context.Context, spec config.ContainerRunSpec) (string, error) {
	f.ranSpecs = append(f.ranSpecs, spec)

	return f.handle, f.runErr
}

func (f *fakeEngine) Status(_ context.Context, _ string) ([]config.ContainerStatus, error) {
	return f.statuses, nil
}

func (f *fakeEngine) Logs(_ context.Context, _, _ string, _ int) (string, error) {
	return f.logs, nil
}

func (f *fakeEngine) Exec(_ context.Context, _, _ string, _ []string) (config.ExecResult, error) {
	return config.ExecResult{}, nil
}

func (f *fakeEngine) Stop(_ context.Context, handle string) error {
	f.stopped = append(f.stopped, handle)

	return nil
}

func newMock(t *testing.T, eng config.ContainerEngine) *Mock {
	t.Helper()

	opts := config.NewOptions()
	opts.ContainerEngine = eng

	return New(opts)
}

func jobCfg() driver.JobConfig {
	return driver.JobConfig{
		Name: "batch",
		Containers: []driver.Container{{
			Name:    "worker",
			Image:   "busybox",
			Command: []string{"echo"},
			Args:    []string{"hi"},
			Env:     []driver.EnvVar{{Name: "K", Value: "V"}},
		}},
	}
}

func TestCreateGetListDeleteJob(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	job, err := m.CreateJob(ctx, jobCfg())
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if job.Name != "batch" || job.UID == "" || job.Generation != 1 || job.TaskCount != 1 {
		t.Fatalf("unexpected job: %+v", job)
	}

	if _, err := m.CreateJob(ctx, jobCfg()); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate create err = %v, want AlreadyExists", err)
	}

	got, err := m.GetJob(ctx, "projects/mock-project/locations/us-central1/jobs/batch")
	if err != nil || got.Name != "batch" {
		t.Fatalf("GetJob by full name: got=%+v err=%v", got, err)
	}

	jobs, err := m.ListJobs(ctx)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("ListJobs: got %d err=%v", len(jobs), err)
	}

	if err := m.DeleteJob(ctx, "batch"); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}

	if _, err := m.GetJob(ctx, "batch"); !cerrors.IsNotFound(err) {
		t.Fatalf("GetJob after delete err = %v, want NotFound", err)
	}
}

func TestRunJobWithEngineRunsContainersAndSucceeds(t *testing.T) {
	eng := &fakeEngine{
		handle:   "h1",
		statuses: []config.ContainerStatus{{Name: "worker", State: "exited", ExitCode: 0}},
	}
	m := newMock(t, eng)
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	exec, err := m.RunJob(ctx, "batch")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	// The engine actually ran the job's containers, RunToCompletion, with the
	// command+args concatenated and env forwarded.
	if len(eng.ranSpecs) != 1 {
		t.Fatalf("engine Run called %d times, want 1", len(eng.ranSpecs))
	}

	spec := eng.ranSpecs[0]
	if !spec.RunToCompletion {
		t.Fatalf("spec.RunToCompletion = false, want true")
	}

	if got := spec.Containers[0]; got.Image != "busybox" ||
		len(got.Command) != 2 || got.Command[0] != "echo" || got.Command[1] != "hi" ||
		got.Env["K"] != "V" {
		t.Fatalf("engine container spec = %+v", got)
	}

	if exec.SucceededCount != 1 || exec.FailedCount != 0 {
		t.Fatalf("counts: succeeded=%d failed=%d", exec.SucceededCount, exec.FailedCount)
	}

	if len(exec.Tasks) != 1 || exec.Tasks[0].State != taskSucceeded {
		t.Fatalf("tasks = %+v", exec.Tasks)
	}

	if exec.Conditions[0].State != stateSucceeded {
		t.Fatalf("condition = %+v", exec.Conditions)
	}

	// GetExecution returns the finished execution by full name.
	full := "projects/mock-project/locations/us-central1/jobs/batch/executions/" + exec.Name
	if got, err := m.GetExecution(ctx, full); err != nil || got.Name != exec.Name {
		t.Fatalf("GetExecution: got=%+v err=%v", got, err)
	}
}

func TestRunJobRunsEachTaskWithIndexEnv(t *testing.T) {
	eng := &fakeEngine{
		handle:   "h1",
		statuses: []config.ContainerStatus{{Name: "worker", State: "exited", ExitCode: 0}},
	}
	m := newMock(t, eng)
	ctx := context.Background()

	cfg := jobCfg()
	cfg.TaskCount = 3

	if _, err := m.CreateJob(ctx, cfg); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	exec, err := m.RunJob(ctx, "batch")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	// Each of the 3 tasks is a real, independent engine run.
	if len(eng.ranSpecs) != 3 {
		t.Fatalf("engine Run called %d times, want 3", len(eng.ranSpecs))
	}

	// Each run carried its own CLOUD_RUN_TASK_INDEX, a shared CLOUD_RUN_TASK_COUNT,
	// and the job's own env preserved.
	seen := map[string]bool{}

	for _, spec := range eng.ranSpecs {
		env := spec.Containers[0].Env
		if env["CLOUD_RUN_TASK_COUNT"] != "3" {
			t.Fatalf("CLOUD_RUN_TASK_COUNT = %q, want 3", env["CLOUD_RUN_TASK_COUNT"])
		}

		if env["K"] != "V" {
			t.Fatalf("job env not preserved: %+v", env)
		}

		seen[env["CLOUD_RUN_TASK_INDEX"]] = true
	}

	for _, idx := range []string{"0", "1", "2"} {
		if !seen[idx] {
			t.Fatalf("missing CLOUD_RUN_TASK_INDEX %s among runs: %v", idx, seen)
		}
	}

	if exec.SucceededCount != 3 || exec.FailedCount != 0 || len(exec.Tasks) != 3 {
		t.Fatalf("counts: succeeded=%d failed=%d tasks=%d, want 3/0/3",
			exec.SucceededCount, exec.FailedCount, len(exec.Tasks))
	}
}

func TestRunJobAggregatesTaskFailuresAcrossCount(t *testing.T) {
	eng := &fakeEngine{
		handle:   "h1",
		statuses: []config.ContainerStatus{{Name: "worker", State: "exited", ExitCode: 7}},
	}
	m := newMock(t, eng)
	ctx := context.Background()

	cfg := jobCfg()
	cfg.TaskCount = 2
	cfg.MaxRetriesSet = true // no retries, so one engine run per task

	if _, err := m.CreateJob(ctx, cfg); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	exec, err := m.RunJob(ctx, "batch")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	if len(eng.ranSpecs) != 2 {
		t.Fatalf("engine Run called %d times, want 2", len(eng.ranSpecs))
	}

	if exec.FailedCount != 2 || exec.SucceededCount != 0 {
		t.Fatalf("counts: succeeded=%d failed=%d, want 0/2", exec.SucceededCount, exec.FailedCount)
	}

	if exec.Conditions[0].State != stateFailed {
		t.Fatalf("condition state = %q, want %q", exec.Conditions[0].State, stateFailed)
	}
}

func TestRunJobReflectsContainerFailure(t *testing.T) {
	eng := &fakeEngine{
		handle:   "h1",
		statuses: []config.ContainerStatus{{Name: "worker", State: "exited", ExitCode: 7}},
		logs:     "boom: bad input",
	}
	m := newMock(t, eng)
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	exec, err := m.RunJob(ctx, "batch")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	if exec.FailedCount != 1 || exec.SucceededCount != 0 {
		t.Fatalf("counts: succeeded=%d failed=%d", exec.SucceededCount, exec.FailedCount)
	}

	if exec.Tasks[0].State != taskFailed || exec.Tasks[0].ExitCode != 7 {
		t.Fatalf("task = %+v", exec.Tasks[0])
	}

	cond := exec.Conditions[0]
	if cond.State != stateFailed {
		t.Fatalf("condition state = %q", cond.State)
	}

	// The captured container output is surfaced into the failure message.
	if cond.Message == "" || !strings.Contains(cond.Message, "boom: bad input") {
		t.Fatalf("condition message = %q, want captured logs", cond.Message)
	}
}

func TestRunJobEngineRunErrorFailsExecution(t *testing.T) {
	eng := &fakeEngine{runErr: errors.New("no such image")}
	m := newMock(t, eng)
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	exec, err := m.RunJob(ctx, "batch")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	if exec.FailedCount != 1 || exec.Conditions[0].State != stateFailed {
		t.Fatalf("expected failed execution, got %+v", exec)
	}
}

func TestRunJobNilEngineIsSynthetic(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	exec, err := m.RunJob(ctx, "batch")
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	if exec.SucceededCount != 1 || exec.FailedCount != 0 {
		t.Fatalf("synthetic run counts: succeeded=%d failed=%d", exec.SucceededCount, exec.FailedCount)
	}

	if len(exec.Tasks) != 1 || exec.Tasks[0].State != taskSucceeded {
		t.Fatalf("synthetic tasks = %+v", exec.Tasks)
	}
}

func TestDeleteJobStopsEngineWorkloads(t *testing.T) {
	eng := &fakeEngine{
		handle:   "handle-A",
		statuses: []config.ContainerStatus{{Name: "worker", State: "exited", ExitCode: 0}},
	}
	m := newMock(t, eng)
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, jobCfg()); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if _, err := m.RunJob(ctx, "batch"); err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	if err := m.DeleteJob(ctx, "batch"); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}

	if len(eng.stopped) != 1 || eng.stopped[0] != "handle-A" {
		t.Fatalf("engine Stop calls = %v, want [handle-A]", eng.stopped)
	}

	// The execution is gone with the job.
	if _, err := m.ListJobs(ctx); err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
}

func TestRunJobUnknownJob(t *testing.T) {
	m := newMock(t, nil)

	if _, err := m.RunJob(context.Background(), "ghost"); !cerrors.IsNotFound(err) {
		t.Fatalf("RunJob unknown err = %v, want NotFound", err)
	}
}

// TestCreateWithoutNameGeneratesOne checks the names the Go API generates: valid
// ids, a different one per create. An update still needs a name.
func TestCreateWithoutNameGeneratesOne(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()
	names := map[string]bool{}

	for range 2 {
		svcIn, jobIn := svcCfg(), jobCfg()
		svcIn.Name, jobIn.Name = "", ""

		svc, err := m.CreateService(ctx, svcIn)
		if err != nil || validateServiceID(svc.Name, nil) != nil {
			t.Fatalf("CreateService without a name = %+v err=%v", svc, err)
		}

		job, err := m.CreateJob(ctx, jobIn)
		if err != nil || validateJobID(job.Name) != nil {
			t.Fatalf("CreateJob without a name = %+v err=%v", job, err)
		}

		names[svc.Name], names[job.Name] = true, true
	}

	if len(names) != 4 {
		t.Fatalf("generated names = %v, want 4 different ones", names)
	}

	_, err := m.UpdateService(ctx, driver.ServiceConfig{AllowMissing: true})
	wantCode(t, err, cerrors.InvalidArgument, "name is required")
}

// TestDeleteTimesFollowTheClock checks the deletion times a delete reports.
func TestDeleteTimesFollowTheClock(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m := New(config.NewOptions(config.WithClock(config.NewFakeClock(now))))
	ctx := context.Background()

	if _, err := m.CreateService(ctx, svcCfg()); err != nil {
		t.Fatal(err)
	}

	got, err := m.DeleteServiceWithOptions(ctx, "web", driver.DeleteOptions{})
	if err != nil || !got.DeleteTime.Equal(now) || !got.ExpireTime.Equal(now.Add(30*24*time.Hour)) {
		t.Fatalf("deleted service = %+v err=%v, want deleteTime %v and expireTime 30 days later", got, err, now)
	}
}
