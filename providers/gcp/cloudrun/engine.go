package cloudrun

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	"github.com/stackshy/cloudemu/v2/services/container/containerengine"
)

const engineStateExited = "exited"

// RunJob creates one Execution of the named job and runs it to completion. When
// a ContainerEngine is wired the execution runs real containers and reflects
// their exit codes; otherwise it is a synthetic success.
//
//cloudemu:operation lro
func (m *Mock) RunJob(ctx context.Context, name string) (*driver.Execution, error) {
	return m.RunJobWithOptions(ctx, name, driver.RunOptions{})
}

// RunJobWithOptions is RunJob with per-run overrides and validateOnly.
//
//cloudemu:operation lro
func (m *Mock) RunJobWithOptions(ctx context.Context, name string, opts driver.RunOptions) (*driver.Execution, error) {
	jobName := lastSegment(name)

	m.mu.Lock()

	job, key, ok := find(ctx, m, m.jobs, name)
	if !ok {
		m.mu.Unlock()

		return nil, cerrors.Newf(cerrors.NotFound, "job %q not found", jobName)
	}

	if err := checkEtag(opts.Etag, job.Etag); err != nil {
		m.mu.Unlock()

		return nil, err
	}

	containers, err := applyOverrides(job.Containers, &opts)
	if err != nil {
		m.mu.Unlock()

		return nil, err
	}

	taskCount := job.TaskCount
	if opts.TaskCount > 0 {
		taskCount = opts.TaskCount
	}

	timeout := job.Timeout
	if opts.Timeout != "" {
		timeout = opts.Timeout
	}

	exec := newExecution(job, m.opts.Clock.Now())
	exec.TaskCount = taskCount
	exec.Parallelism = executionParallelism(job.Parallelism, taskCount)
	exec.Timeout = timeout
	exec.Containers = cloneContainers(containers)

	if opts.ValidateOnly {
		m.mu.Unlock()

		return exec.Clone(), nil
	}

	_, _ = m.jobs.Mutate(key, func(p **driver.Job) error {
		(*p).ExecutionCount++

		return nil
	})

	m.mu.Unlock()

	// Run outside the lock: an engine-backed run blocks until the containers
	// exit (RunToCompletion), and must not hold the store mutex meanwhile.
	m.runExecution(ctx, exec, containers)

	m.mu.Lock()
	exec.CompletionTime = m.opts.Clock.Now()
	exec.UpdateTime = exec.CompletionTime
	exec.Etag = executionEtag(exec)
	nameTasks(exec)
	m.executions.Set(executionKey(exec), exec)

	_, _ = m.jobs.Mutate(key, func(p **driver.Job) error {
		(*p).LatestCreatedExecution = &driver.ExecutionReference{
			Name:           exec.Name,
			CreateTime:     exec.CreateTime,
			CompletionTime: exec.CompletionTime,
		}

		return nil
	})

	m.mu.Unlock()

	return exec.Clone(), nil
}

// newExecution returns an execution of job, created at now, with what it takes
// from the job's template and no run can override.
func newExecution(job *driver.Job, now time.Time) *driver.Execution {
	return &driver.Execution{
		Name:                 job.Name + "-" + newID(execSuffixBytes),
		JobName:              job.Name,
		Project:              job.Project,
		Location:             job.Location,
		UID:                  idgen.UUID(),
		Generation:           1,
		ObservedGeneration:   1,
		CreateTime:           now,
		StartTime:            now,
		UpdateTime:           now,
		LaunchStage:          job.LaunchStage,
		MaxRetries:           job.MaxRetries,
		ServiceAccount:       job.ServiceAccount,
		ExecutionEnvironment: job.ExecutionEnvironment,
		VPCAccess:            cloneVPCAccess(job.VPCAccess),
		Settings:             cloneExecutionSettings(job.ExecutionTemplate),
		Task:                 cloneTaskSettings(job.Task),
	}
}

// executionParallelism is how many of taskCount tasks run at once. A job that
// sets no parallelism runs as many as possible.
func executionParallelism(parallelism, taskCount int) int {
	if parallelism == 0 {
		return taskCount
	}

	return min(parallelism, taskCount)
}

// runExecution drives exec's tasks to a terminal state, via the configured
// ContainerEngine when one is wired, or synthetically otherwise. Cloud Run runs
// TaskCount tasks per execution; each task is a real, independent container run
// (with the per-task CLOUD_RUN_TASK_* env the real service injects), and the
// execution's counts aggregate the observed per-task outcomes.
func (m *Mock) runExecution(
	ctx context.Context, exec *driver.Execution, containers []driver.Container,
) {
	if m.opts.ContainerEngine == nil {
		markSynthetic(exec)

		return
	}

	count := exec.TaskCount
	if count > maxTaskCount {
		count = maxTaskCount
	}

	if count < 0 {
		count = 0
	}

	// Resolved values go only to the engine; the execution keeps the refs.
	containers, secretErr := m.resolveSecrets(ctx, exec.Project, containers)
	if secretErr != nil {
		failExecution(exec, count, secretErr.Error())

		return
	}

	// Not pre-sized from the request: count is capped above, and appending keeps
	// the allocation proportional to tasks actually run.
	var tasks []driver.Task

	succeeded := 0
	failMsg := ""

	for idx := 0; idx < count; idx++ {
		task, msg := m.runTaskWithRetries(ctx, exec, containers, idx)
		tasks = append(tasks, task)

		if task.State == taskSucceeded {
			succeeded++
		} else if failMsg == "" {
			failMsg = msg
		}
	}

	aggregateExecution(exec, tasks, succeeded, failMsg)
}

// runTaskWithRetries re-runs a failed task up to exec.MaxRetries times, recording
// how many retries it took, as Cloud Run does.
func (m *Mock) runTaskWithRetries(
	ctx context.Context, exec *driver.Execution, containers []driver.Container, taskIndex int,
) (task driver.Task, failMsg string) {
	for attempt := 0; ; attempt++ {
		task, failMsg = m.runTask(ctx, exec, containers, taskIndex, attempt)
		task.Retried = attempt

		if task.State == taskSucceeded || attempt >= exec.MaxRetries || ctx.Err() != nil {
			return task, failMsg
		}
	}
}

// runTask runs one task's containers to completion and returns its outcome and,
// on failure, a message describing why. taskIndex/taskCount are injected into the
// containers' environment as CLOUD_RUN_TASK_INDEX/CLOUD_RUN_TASK_COUNT.
func (m *Mock) runTask(
	ctx context.Context, exec *driver.Execution, containers []driver.Container, taskIndex, attempt int,
) (task driver.Task, failMsg string) {
	runName := exec.Name + "-" + strconv.Itoa(taskIndex)
	if attempt > 0 {
		runName += "-retry" + strconv.Itoa(attempt)
	}

	spec := config.ContainerRunSpec{
		Name:            runName,
		Containers:      engineContainers(containers, exec, taskIndex, attempt),
		RunToCompletion: true,
	}

	handle, statuses, err := containerengine.Run(ctx, m.opts.ContainerEngine, spec)
	if err != nil {
		msg := "container run failed: " + err.Error()

		return driver.Task{Index: taskIndex, State: taskFailed, ExitCode: 1}, msg
	}

	if handle == "" { // engine present but no-op (e.g. nothing to run)
		return driver.Task{Index: taskIndex, State: taskSucceeded}, ""
	}

	m.recordHandle(executionJobKey(exec), handle)

	return m.taskOutcome(ctx, handle, statuses, taskIndex)
}

// taskOutcome turns one task's observed container statuses into its outcome. The
// task succeeds only when every container exited 0; the highest exit code
// observed is the task exit code (at least 1 on failure).
func (m *Mock) taskOutcome(
	ctx context.Context, handle string, statuses []config.ContainerStatus, taskIndex int,
) (task driver.Task, failMsg string) {
	cstats := make([]driver.ContainerStatus, 0, len(statuses))
	maxExit := 0
	allExited := true

	for _, s := range statuses {
		cstats = append(cstats, driver.ContainerStatus{Name: s.Name, State: s.State, ExitCode: s.ExitCode})

		if s.ExitCode > maxExit {
			maxExit = s.ExitCode
		}

		if s.State != engineStateExited {
			allExited = false
		}
	}

	if allExited && maxExit == 0 {
		return driver.Task{Index: taskIndex, State: taskSucceeded, Containers: cstats}, ""
	}

	exit := maxExit
	if exit == 0 {
		exit = 1
	}

	return driver.Task{Index: taskIndex, State: taskFailed, ExitCode: exit, Containers: cstats},
		m.failureMessage(ctx, handle, statuses, maxExit)
}

// aggregateExecution rolls the per-task outcomes up onto the execution: its task
// list, counts, terminal condition, and log URI. The execution succeeds only when
// every task succeeded.
func aggregateExecution(exec *driver.Execution, tasks []driver.Task, succeeded int, failMsg string) {
	exec.Tasks = tasks
	exec.SucceededCount = succeeded
	exec.FailedCount = len(tasks) - succeeded
	exec.LogURI = logURI(exec)

	if exec.FailedCount == 0 {
		exec.Conditions = []driver.Condition{{Type: condCompleted, State: stateSucceeded}}

		return
	}

	exec.Conditions = []driver.Condition{{Type: condCompleted, State: stateFailed, Reason: "Failed", Message: failMsg}}
}

// engineContainers maps a job's containers onto the engine's neutral spec. The
// engine models a single command list, so Cloud Run's command (entrypoint) and
// args are concatenated, entrypoint first. The job container contract variables
// are overlaid onto each container's env.
func engineContainers(in []driver.Container, exec *driver.Execution, taskIndex, attempt int) []config.ContainerSpec {
	out := make([]config.ContainerSpec, 0, len(in))

	for i := range in {
		cmd := append(append([]string(nil), in[i].Command...), in[i].Args...)
		out = append(out, config.ContainerSpec{
			Name:    in[i].Name,
			Image:   in[i].Image,
			Command: cmd,
			Env:     taskEnv(in[i].Env, exec, taskIndex, attempt),
		})
	}

	return out
}

const (
	envJob         = "CLOUD_RUN_JOB"
	envExecution   = "CLOUD_RUN_EXECUTION"
	envTaskIndex   = "CLOUD_RUN_TASK_INDEX"
	envTaskAttempt = "CLOUD_RUN_TASK_ATTEMPT"
	envTaskCount   = "CLOUD_RUN_TASK_COUNT"
)

// taskEnv copies a container's env and overlays the variables Cloud Run injects
// for each task attempt.
func taskEnv(base []driver.EnvVar, exec *driver.Execution, taskIndex, attempt int) map[string]string {
	env := make(map[string]string, len(base)+len(jobReservedEnv()))
	for _, e := range base {
		env[e.Name] = e.Value
	}

	env[envJob] = exec.JobName
	env[envExecution] = exec.Name
	env[envTaskIndex] = strconv.Itoa(taskIndex)
	env[envTaskAttempt] = strconv.Itoa(attempt)
	env[envTaskCount] = strconv.Itoa(exec.TaskCount)

	return env
}

// failExecution fails every task without running it.
func failExecution(exec *driver.Execution, count int, msg string) {
	aggregateExecution(exec, buildTasks(count, taskFailed, 1, nil), 0, msg)
}

// failureMessage builds a task-failure condition message, enriching it with the
// captured output of the containers that failed so a caller sees why.
func (m *Mock) failureMessage(
	ctx context.Context, handle string, statuses []config.ContainerStatus, maxExit int,
) string {
	var b strings.Builder

	b.WriteString("task failed with exit code ")
	b.WriteString(strconv.Itoa(maxExit))

	for _, s := range statuses {
		if s.State == engineStateExited && s.ExitCode == 0 {
			continue
		}

		logs, err := containerengine.Logs(ctx, m.opts.ContainerEngine, handle, s.Name, 0)
		if err != nil || logs == "" {
			continue
		}

		b.WriteString("\n[")
		b.WriteString(s.Name)
		b.WriteString("] ")
		b.WriteString(strings.TrimRight(logs, "\n"))
	}

	return b.String()
}

// markSucceeded records exec as fully succeeded: every task ran the containers
// to a clean exit.
func markSucceeded(exec *driver.Execution, cstats []driver.ContainerStatus) {
	exec.Tasks = buildTasks(exec.TaskCount, taskSucceeded, 0, cstats)
	exec.SucceededCount = exec.TaskCount
	exec.Conditions = []driver.Condition{{Type: condCompleted, State: stateSucceeded}}
	exec.LogURI = logURI(exec)
}

// markSynthetic records a clean success without any container statuses: the
// no-engine path, where the execution is a stub.
func markSynthetic(exec *driver.Execution) {
	markSucceeded(exec, nil)
}

// buildTasks materializes count identical succeeded tasks for the no-engine
// synthetic path, where there are no observed container statuses to aggregate.
func buildTasks(count int, state string, exitCode int, cstats []driver.ContainerStatus) []driver.Task {
	if count > maxTaskCount {
		count = maxTaskCount
	}

	if count < 0 {
		count = 0
	}

	var tasks []driver.Task

	for i := 0; i < count; i++ {
		tasks = append(tasks, driver.Task{
			Index:      i,
			State:      state,
			ExitCode:   exitCode,
			Containers: append([]driver.ContainerStatus(nil), cstats...),
		})
	}

	return tasks
}

// recordHandle appends an engine handle to the job's handle list so DeleteJob
// can stop the containers later.
func (m *Mock) recordHandle(key, handle string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	handles, _ := m.engineHandles.Get(key)
	m.engineHandles.Set(key, append(handles, handle))
}

// stopHandles tears down each engine-backed workload; best-effort.
func (m *Mock) stopHandles(ctx context.Context, handles []string) {
	for _, h := range handles {
		_ = containerengine.Stop(ctx, m.opts.ContainerEngine, h)
	}
}

func logURI(exec *driver.Execution) string {
	return "https://console.cloud.google.com/run/jobs/executions/" + exec.Name + "/logs"
}
