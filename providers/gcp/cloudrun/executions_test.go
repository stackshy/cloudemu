package cloudrun

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func newMockWithJob(t *testing.T) *Mock {
	t.Helper()

	m := New(config.NewOptions())

	_, err := m.CreateJob(context.Background(), driver.JobConfig{
		Name: "j", TaskCount: 2, Containers: []driver.Container{{Name: "c", Image: "img", Args: []string{"x"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return m
}

func TestCancelExecutionCancelsUnfinishedTasks(t *testing.T) {
	m := newMockWithJob(t)
	ctx := context.Background()

	exec, err := m.RunJob(ctx, "j")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an in-flight execution: one task done, one still running.
	m.mu.Lock()
	stored, _ := m.executions.Get(executionKey(exec))
	stored.Tasks[1].State = taskRunning
	stored.SucceededCount, stored.RunningCount = 1, 1
	m.mu.Unlock()

	got, err := m.CancelExecution(ctx, exec.Name)
	if err != nil {
		t.Fatal(err)
	}

	if got.CancelledCount != 1 || got.RunningCount != 0 || got.SucceededCount != 1 ||
		got.Tasks[1].State != taskCanceled || got.Tasks[0].State != taskSucceeded ||
		got.Conditions[0].State != stateFailed || got.Conditions[0].Reason != reasonCancel {
		t.Fatalf("canceled execution = %+v", got)
	}

	if _, err := m.CancelExecution(ctx, "nope"); !cerrors.IsNotFound(err) {
		t.Fatalf("cancel missing = %v, want NotFound", err)
	}
}

func TestTasksAndDeleteExecution(t *testing.T) {
	m := newMockWithJob(t)
	ctx := context.Background()

	exec, _ := m.RunJob(ctx, "j")

	tasks, err := m.ListTasks(ctx, exec.Name)
	if err != nil || len(tasks) != 2 || tasks[1].Name != exec.Name+"-1" || tasks[1].Job != "j" {
		t.Fatalf("tasks = %+v err=%v", tasks, err)
	}

	task, err := m.GetTask(ctx, "projects/mock-project/locations/us-central1/jobs/j/executions/"+exec.Name+"/tasks/"+exec.Name+"-0")
	if err != nil || task.Index != 0 {
		t.Fatalf("task = %+v err=%v", task, err)
	}

	for _, bad := range []string{exec.Name + "-7", exec.Name + "-x", "zzz", "nojob-1"} {
		if _, err := m.GetTask(ctx, bad); !cerrors.IsNotFound(err) {
			t.Errorf("GetTask(%q) = %v, want NotFound", bad, err)
		}
	}

	if _, err := m.DeleteExecution(ctx, exec.Name); err != nil {
		t.Fatal(err)
	}

	if _, err := m.ListTasks(ctx, exec.Name); !cerrors.IsNotFound(err) {
		t.Fatalf("tasks after delete = %v, want NotFound", err)
	}

	if _, err := m.DeleteExecution(ctx, exec.Name); !cerrors.IsNotFound(err) {
		t.Fatalf("second delete = %v, want NotFound", err)
	}
}

func TestRunJobWithOptions(t *testing.T) {
	m := newMockWithJob(t)
	ctx := context.Background()

	exec, err := m.RunJobWithOptions(ctx, "j", driver.RunOptions{
		TaskCount:          4,
		Timeout:            "5s",
		ContainerOverrides: []driver.ContainerOverride{{ClearArgs: true, Env: []driver.EnvVar{{Name: "K", Value: "V"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	c := exec.Containers[0]
	if exec.TaskCount != 4 || len(exec.Tasks) != 4 || exec.Timeout != "5s" || len(c.Args) != 0 || len(c.Env) != 1 {
		t.Fatalf("execution = %+v", exec)
	}

	job, _ := m.GetJob(ctx, "j")
	if job.TaskCount != 2 || len(job.Containers[0].Args) != 1 {
		t.Fatalf("job mutated: %+v", job)
	}

	before := job.ExecutionCount

	if _, err := m.RunJobWithOptions(ctx, "j", driver.RunOptions{ValidateOnly: true}); err != nil {
		t.Fatal(err)
	}

	if job, _ = m.GetJob(ctx, "j"); job.ExecutionCount != before {
		t.Fatal("validateOnly run counted as an execution")
	}

	bad := []driver.RunOptions{
		{TaskCount: -1},
		{TaskCount: maxTaskCount + 1},
		{ContainerOverrides: []driver.ContainerOverride{{Name: "ghost"}}},
	}
	for _, o := range bad {
		if _, err := m.RunJobWithOptions(ctx, "j", o); !cerrors.IsInvalidArgument(err) {
			t.Errorf("RunJobWithOptions(%+v) = %v, want InvalidArgument", o, err)
		}
	}
}

func TestValidationRejectsBadInput(t *testing.T) {
	m := New(config.NewOptions())
	ctx := context.Background()
	ok := []driver.Container{{Image: "i"}}

	jobs := []driver.JobConfig{
		{Name: "Bad", Containers: ok},
		{Name: "9lives", Containers: ok},
		{Name: "trail-", Containers: ok},
		{Name: "j", Containers: ok, TaskCount: -1},
		{Name: "j", Containers: ok, TaskCount: maxTaskCount + 1},
		{Name: "j", Containers: ok, Parallelism: -1},
		{Name: "j"},
		{Name: "j", Containers: []driver.Container{{Name: "x"}}},
	}
	for _, cfg := range jobs {
		if _, err := m.CreateJob(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CreateJob(%+v) = %v, want InvalidArgument", cfg, err)
		}
	}

	svcs := []driver.ServiceConfig{
		{Name: "Bad_Name", Containers: ok},
		{Name: "a" + strings.Repeat("b", 49), Containers: ok},
		{Name: "s"},
	}
	for _, cfg := range svcs {
		if _, err := m.CreateService(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CreateService(%q) = %v, want InvalidArgument", cfg.Name, err)
		}
	}

	if _, err := m.CreateJob(ctx, driver.JobConfig{Name: "ok-1", Containers: ok}); err != nil {
		t.Fatalf("valid job: %v", err)
	}
}

func TestRunOverrideReplacesEnvSource(t *testing.T) {
	m := New(config.NewOptions())
	ctx := context.Background()

	_, err := m.CreateJob(ctx, driver.JobConfig{Name: "j", Containers: []driver.Container{{
		Image: "i",
		Env: []driver.EnvVar{
			{Name: "TOKEN", Value: "lit"}, {Name: "KEEP", Value: "k"}, {Name: "PLAIN", Secret: "old", SecretVersion: "2"},
		},
	}}})
	requireNoError(t, err)

	exec, err := m.RunJobWithOptions(ctx, "j", driver.RunOptions{ContainerOverrides: []driver.ContainerOverride{{
		Env: []driver.EnvVar{{Name: "TOKEN", Secret: "s", SecretVersion: "1"}, {Name: "PLAIN", Value: "v"}},
	}}})
	requireNoError(t, err)

	want := []driver.EnvVar{
		{Name: "TOKEN", Secret: "s", SecretVersion: "1"}, {Name: "KEEP", Value: "k"}, {Name: "PLAIN", Value: "v"},
	}
	if got := exec.Containers[0].Env; !slices.Equal(got, want) {
		t.Fatalf("env = %+v, want %+v", got, want)
	}

	job, err := m.GetJob(ctx, "j")
	requireNoError(t, err)

	if got := job.Containers[0].Env[0]; got.Value != "lit" || got.Secret != "" {
		t.Fatalf("override changed the job: %+v", got)
	}
}

func TestExecutionEtagPreconditions(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, driver.JobConfig{
		Name: "j", Containers: []driver.Container{{Image: "img"}},
	}); err != nil {
		t.Fatal(err)
	}

	exec, err := m.RunJob(ctx, "j")
	if err != nil || exec.Etag == "" {
		t.Fatalf("execution = %+v err=%v, want an etag", exec, err)
	}

	m.mu.Lock()
	stored, _ := m.executions.Get(executionKey(exec))
	stored.Tasks[0].State = taskRunning
	m.mu.Unlock()
	clock.Advance(time.Second)

	_, err = m.CancelExecutionWithOptions(ctx, exec.Name, driver.CancelOptions{Etag: "stale"})
	if cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("cancel with a stale etag = %v, want Aborted", err)
	}

	got, err := m.CancelExecutionWithOptions(ctx, exec.Name, driver.CancelOptions{Etag: exec.Etag, ValidateOnly: true})
	if err != nil || got.CancelledCount != 0 || got.Etag != exec.Etag {
		t.Fatalf("validateOnly cancel = %+v err=%v, want the execution unchanged", got, err)
	}

	got, err = m.CancelExecutionWithOptions(ctx, exec.Name, driver.CancelOptions{Etag: exec.Etag})
	if err != nil || got.CancelledCount != 1 || got.Etag == exec.Etag {
		t.Fatalf("cancel = %+v err=%v, want 1 canceled task and a new etag", got, err)
	}

	_, err = m.DeleteExecutionWithOptions(ctx, exec.Name, driver.DeleteOptions{Etag: exec.Etag})
	if cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("delete with the etag from before the cancel = %v, want Aborted", err)
	}

	if _, err = m.DeleteExecutionWithOptions(ctx, exec.Name, driver.DeleteOptions{ValidateOnly: true}); err != nil {
		t.Fatal(err)
	}

	if _, err = m.DeleteExecutionWithOptions(ctx, exec.Name, driver.DeleteOptions{Etag: got.Etag}); err != nil {
		t.Fatalf("delete with the current etag after a validateOnly delete = %v", err)
	}
}

// A snapshot written before executions stored their etag must not make every
// precondition fail against an empty one.
func TestRestoreFillsExecutionEtag(t *testing.T) {
	m := newMockWithJob(t)
	ctx := context.Background()

	exec, err := m.RunJob(ctx, "j")
	if err != nil {
		t.Fatal(err)
	}

	m.mu.Lock()
	stored, _ := m.executions.Get(executionKey(exec))
	stored.Etag, stored.UpdateTime, stored.ObservedGeneration, stored.Parallelism = "", time.Time{}, 0, 0
	m.mu.Unlock()

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := New(config.NewOptions())
	if err = restored.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got, err := restored.GetExecution(ctx, exec.Name)
	if err != nil || got.Etag != exec.Etag {
		t.Fatalf("restored execution = %+v err=%v, want etag %q", got, err, exec.Etag)
	}

	if !got.UpdateTime.Equal(exec.CompletionTime) || got.ObservedGeneration != 1 || got.Parallelism != exec.TaskCount {
		t.Fatalf("restored execution = %+v, want the update time, observed generation and parallelism filled in", got)
	}
}

// TestExecutionStatusFields pins GCP-141: an execution reports its own
// parallelism, which never exceeds its task count, and when it last changed.
func TestExecutionStatusFields(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))
	ctx := context.Background()

	for _, tt := range []struct{ parallelism, taskCount, override, want int }{
		{2, 4, 0, 2}, {0, 4, 0, 4}, {5, 3, 0, 3}, {2, 4, 1, 1},
	} {
		cfg := driver.JobConfig{
			Name: "j", Parallelism: tt.parallelism, TaskCount: tt.taskCount, AllowMissing: true,
			Containers: []driver.Container{{Image: "img"}},
		}
		if _, err := m.UpdateJob(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		exec, err := m.RunJobWithOptions(ctx, "j", driver.RunOptions{TaskCount: tt.override})
		if err != nil || exec.Parallelism != tt.want {
			t.Errorf("parallelism %d of %d tasks (override %d) = %+v err=%v, want %d",
				tt.parallelism, tt.taskCount, tt.override, exec, err, tt.want)
		}
	}

	exec, err := m.RunJob(ctx, "j")
	if err != nil || !exec.UpdateTime.Equal(exec.CompletionTime) || exec.ObservedGeneration != exec.Generation {
		t.Fatalf("execution = %+v err=%v, want an update time and an observed generation", exec, err)
	}

	m.mu.Lock()
	stored, _ := m.executions.Get(executionKey(exec))
	stored.Tasks[0].State = taskRunning
	m.mu.Unlock()
	clock.Advance(time.Second)

	got, err := m.CancelExecution(ctx, exec.Name)
	if err != nil || !got.UpdateTime.Equal(clock.Now()) {
		t.Fatalf("canceled execution = %+v err=%v, want it updated at %v", got, err, clock.Now())
	}
}

func TestGetExecutionTaskOfAnotherExecution(t *testing.T) {
	m := newMockWithJob(t)

	first, err := m.RunJob(t.Context(), "j")
	if err != nil {
		t.Fatal(err)
	}

	second, err := m.RunJob(t.Context(), "j")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetExecutionTask(t.Context(), first.Name, first.Name+"-0"); err != nil {
		t.Errorf("own task: %v", err)
	}

	if _, err := m.GetExecutionTask(t.Context(), first.Name, second.Name+"-0"); !cerrors.IsNotFound(err) {
		t.Errorf("task of another execution = %v, want NotFound", err)
	}
}
