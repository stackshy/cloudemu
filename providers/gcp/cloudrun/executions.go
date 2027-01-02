package cloudrun

import (
	"context"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	taskCanceled   = "Canceled"
	taskRunning    = "Running"
	taskPending    = "Pending"
	reasonCancel   = "Canceled"
	msgCanceled    = "Execution was canceled."
	minTaskIDParts = 2
)

// applyOverrides returns a copy of the job's containers with a run's container
// overrides applied: args replace (or clear), env is merged by name. An
// override naming no container of the job is rejected.
func applyOverrides(base []driver.Container, opts *driver.RunOptions) ([]driver.Container, error) {
	if err := validateOverrides(opts); err != nil {
		return nil, err
	}

	out := cloneContainers(base)

	for i := range opts.ContainerOverrides {
		ov := &opts.ContainerOverrides[i]

		idx := overrideTarget(out, ov.Name)
		if idx < 0 {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "overrides.containerOverrides[%d]: container %q not found", i, ov.Name)
		}

		c := &out[idx]

		switch {
		case ov.ClearArgs:
			c.Args = nil
		case len(ov.Args) > 0:
			c.Args = append([]string(nil), ov.Args...)
		}

		c.Env = mergeEnv(c.Env, ov.Env)
	}

	return out, nil
}

// validateOverrides holds a run's overrides to the rules of the job fields they
// replace.
func validateOverrides(opts *driver.RunOptions) error {
	if opts.TaskCount < 0 {
		return cerrors.New(cerrors.InvalidArgument, "overrides.taskCount must not be negative")
	}

	if opts.TaskCount > maxTaskCount {
		return cerrors.Newf(cerrors.InvalidArgument, "overrides.taskCount must be at most %d", maxTaskCount)
	}

	if err := validateTimeout("overrides.timeout", opts.Timeout, maxJobTimeout); err != nil {
		return err
	}

	for i := range opts.ContainerOverrides {
		at := "overrides.containerOverrides[" + strconv.Itoa(i) + "]"
		if err := validateEnv(at, opts.ContainerOverrides[i].Env, jobReservedEnv()); err != nil {
			return err
		}
	}

	return nil
}

// overrideTarget finds the container an override addresses. An unnamed override
// addresses the only container of a single-container job.
func overrideTarget(cs []driver.Container, name string) int {
	if name == "" {
		if len(cs) == 1 {
			return 0
		}

		return -1
	}

	for i := range cs {
		if cs[i].Name == name {
			return i
		}
	}

	return -1
}

// mergeEnv overlays add onto base by variable name, keeping base order and
// appending new names. An overridden variable takes its whole source, literal or
// secret, from add.
func mergeEnv(base, add []driver.EnvVar) []driver.EnvVar {
	for _, e := range add {
		replaced := false

		for i := range base {
			if base[i].Name == e.Name {
				base[i] = e
				replaced = true

				break
			}
		}

		if !replaced {
			base = append(base, e)
		}
	}

	return base
}

// nameTasks stamps each task with its resource id, uid and parents. A task that
// already has a uid keeps it.
func nameTasks(exec *driver.Execution) {
	for i := range exec.Tasks {
		t := &exec.Tasks[i]
		t.Name = exec.Name + "-" + strconv.Itoa(t.Index)

		if t.UID == "" {
			t.UID = idgen.UUID()
		}

		t.Execution = exec.Name
		t.Job = exec.JobName
		t.Location = exec.Location
	}
}

// executionEtag is the etag of exec's current state. An execution changes last
// when it completes, and canceling moves its completion time.
func executionEtag(exec *driver.Execution) string {
	return newEtag(exec.CompletionTime, exec.Generation)
}

// CancelExecution marks every task that has not finished as canceled and
// records the canceled count. Tasks that already succeeded or failed keep
// their outcome, so canceling a finished execution changes nothing.
//
//cloudemu:operation lro
func (m *Mock) CancelExecution(ctx context.Context, name string) (*driver.Execution, error) {
	return m.CancelExecutionWithOptions(ctx, name, driver.CancelOptions{})
}

// CancelExecutionWithOptions is CancelExecution with an etag precondition and
// validateOnly.
//
//cloudemu:operation lro
//cloudemu:name CancelExecution
func (m *Mock) CancelExecutionWithOptions(
	ctx context.Context, name string, opts driver.CancelOptions,
) (*driver.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	exec, key, ok := find(ctx, m, m.executions, name)
	if !ok || !parentMatchesName(name, parentKindJobs, exec.JobName) {
		return nil, cerrors.Newf(cerrors.NotFound, "execution %q not found", lastSegment(name))
	}

	if err := checkEtag(opts.Etag, exec.Etag); err != nil {
		return nil, err
	}

	if opts.ValidateOnly {
		return exec.Clone(), nil
	}

	var out *driver.Execution

	_, _ = m.executions.Mutate(key, func(p **driver.Execution) error {
		m.cancelTasks(*p)
		out = (*p).Clone()

		return nil
	})

	return out, nil
}

func (m *Mock) cancelTasks(exec *driver.Execution) {
	canceled := 0

	for i := range exec.Tasks {
		if s := exec.Tasks[i].State; s == taskRunning || s == taskPending {
			exec.Tasks[i].State = taskCanceled
			canceled++
		}
	}

	if canceled == 0 {
		return
	}

	exec.CancelledCount += canceled
	exec.RunningCount = 0
	exec.Conditions = []driver.Condition{{
		Type: condCompleted, State: stateFailed, Reason: reasonCancel, Message: msgCanceled,
	}}
	exec.CompletionTime = m.opts.Clock.Now()
	exec.UpdateTime = exec.CompletionTime
	exec.Etag = executionEtag(exec)
}

// DeleteExecution removes an execution and returns the removed value.
//
//cloudemu:operation lro
func (m *Mock) DeleteExecution(ctx context.Context, name string) (*driver.Execution, error) {
	return m.DeleteExecutionWithOptions(ctx, name, driver.DeleteOptions{})
}

// DeleteExecutionWithOptions is DeleteExecution with an etag precondition and
// validateOnly.
//
//cloudemu:operation lro
//cloudemu:name DeleteExecution
func (m *Mock) DeleteExecutionWithOptions(
	ctx context.Context, name string, opts driver.DeleteOptions,
) (*driver.Execution, error) {
	id := lastSegment(name)

	m.mu.Lock()
	defer m.mu.Unlock()

	exec, key, ok := find(ctx, m, m.executions, name)
	if !ok || !parentMatchesName(name, parentKindJobs, exec.JobName) {
		return nil, cerrors.Newf(cerrors.NotFound, "execution %q not found", id)
	}

	if err := checkEtag(opts.Etag, exec.Etag); err != nil {
		return nil, err
	}

	removed := exec.Clone()

	if !opts.ValidateOnly {
		removed.DeleteTime, removed.ExpireTime = m.deletionTimes()
		m.executions.Delete(key)
	}

	return removed, nil
}

// ListTasks returns the tasks of the named execution in index order.
// A "-" segment in place of the location, job or execution name lists across that scope.
func (m *Mock) ListTasks(ctx context.Context, executionName string) ([]driver.Task, error) {
	id := lastSegment(executionName)

	m.mu.Lock()
	defer m.mu.Unlock()

	ref := parseRef(executionName, "", "")
	jobSeg := parseParentSegment(executionName, parentKindJobs)

	if ref.location == wildcardID || jobSeg == wildcardID || ref.id == wildcardID {
		execs, err := m.matchExecutionsLocked(ctx, ref, jobSeg)
		if err != nil {
			return nil, err
		}

		var out []driver.Task

		for i := range execs {
			out = append(out, execs[i].Tasks...)
		}

		return out, nil
	}

	exec, _, ok := find(ctx, m, m.executions, executionName)
	if !ok || !parentMatchesName(executionName, parentKindJobs, exec.JobName) {
		return nil, cerrors.Newf(cerrors.NotFound, "execution %q not found", id)
	}

	return exec.Clone().Tasks, nil
}

// ListTaskExecutions returns the executions whose tasks ListTasks returns for a
// name with a "-" wildcard, each with those tasks, so a caller that needs both
// reads them at once.
//
//cloudemu:name ListTasks
func (m *Mock) ListTaskExecutions(ctx context.Context, executionName string) ([]driver.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.matchExecutionsLocked(ctx, parseRef(executionName, "", ""), parseParentSegment(executionName, parentKindJobs))
}

// matchExecutionsLocked lists the executions matching ref, under the job named
// job ("" for any).
func (m *Mock) matchExecutionsLocked(ctx context.Context, ref resourceRef, job string) ([]driver.Execution, error) {
	execs, err := m.listExecutionsLocked(ctx, resourceRef{ref.project, ref.location, orDefault(job, wildcardID)})
	if err != nil {
		return nil, err
	}

	if ref.id != wildcardID {
		execs = slices.DeleteFunc(execs, func(e driver.Execution) bool { return e.Name != ref.id })
		if len(execs) == 0 {
			return nil, notFound("execution", ref.id)
		}
	}

	return execs, nil
}

// GetTask returns a task by id ({execution}-{index}) or resource name.
func (m *Mock) GetTask(ctx context.Context, name string) (*driver.Task, error) {
	id := lastSegment(name)

	cut := strings.LastIndex(id, "-")
	if cut < 0 || len(id) < minTaskIDParts {
		return nil, cerrors.Newf(cerrors.NotFound, "task %q not found", id)
	}

	idx, err := strconv.Atoi(id[cut+1:])
	if err != nil {
		return nil, cerrors.Newf(cerrors.NotFound, "task %q not found", id)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	exec, _, ok := find(ctx, m, m.executions, strings.TrimSuffix(name, id[cut:]))
	if !ok || !parentMatchesName(name, parentKindJobs, exec.JobName) || idx < 0 || idx >= len(exec.Tasks) {
		return nil, cerrors.Newf(cerrors.NotFound, "task %q not found", id)
	}

	return &exec.Clone().Tasks[idx], nil
}

// GetExecutionTask implements driver.CloudRun.
func (m *Mock) GetExecutionTask(ctx context.Context, execution, name string) (*driver.Task, error) {
	exec, err := m.GetExecution(ctx, execution)
	if err != nil {
		return nil, err
	}

	t, err := m.GetTask(ctx, name)
	if err != nil || t.Execution != exec.Name {
		return nil, cerrors.New(cerrors.NotFound, "task \""+lastSegment(name)+"\" not found")
	}

	return t, nil
}
