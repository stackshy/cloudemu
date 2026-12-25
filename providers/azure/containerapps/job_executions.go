package containerapps

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/cron"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// States a job execution reports.
const (
	ExecutionRunning   = "Running"
	ExecutionStopped   = "Stopped"
	ExecutionSucceeded = "Succeeded"
)

const (
	// executionRunTime is how long an execution stays Running before it
	// succeeds. No container is run.
	executionRunTime = 10 * time.Second
	// executionHistory is how many finished executions a job keeps.
	executionHistory = 100
	// executionSuffixLen is the length of the random part of the name of an
	// execution started by hand.
	executionSuffixLen = 7
)

// JobExecution is one run of a job. EndTime is zero while it runs.
type JobExecution struct {
	Name      string
	JobID     string
	Status    string
	StartTime time.Time
	EndTime   time.Time
	Template  JobTemplate
}

// executionRecord is a stored execution. Its state follows from the clock:
// Running until FinishTime, then Succeeded, or Stopped if it was stopped.
type executionRecord struct {
	Name       string      `json:"name"`
	StartTime  time.Time   `json:"startTime"`
	FinishTime time.Time   `json:"finishTime"`
	Stopped    bool        `json:"stopped,omitempty"`
	Template   JobTemplate `json:"template"`
}

func (e *executionRecord) running(now time.Time) bool {
	return !e.Stopped && now.Before(e.FinishTime)
}

func (e *executionRecord) view(jobID string, now time.Time) JobExecution {
	out := JobExecution{
		Name: e.Name, JobID: jobID, Status: ExecutionSucceeded,
		StartTime: e.StartTime, EndTime: e.FinishTime, Template: cloneJobTemplate(&e.Template),
	}

	switch {
	case e.Stopped:
		out.Status = ExecutionStopped
	case e.running(now):
		out.Status = ExecutionRunning
		out.EndTime = time.Time{}
	}

	return out
}

// StartJob starts an execution of the job, whatever its trigger type. override,
// when set, replaces the containers of the job's template for this run.
func (m *Mock) StartJob(_ context.Context, sub, rg, name string, override *JobTemplate) (JobExecution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, job, err := m.currentJobLocked(sub, rg, name)
	if err != nil {
		return JobExecution{}, err
	}

	tmpl := cloneJobTemplate(&job.Template)

	if override != nil && len(override.Containers)+len(override.InitContainers) > 0 {
		o := cloneJobTemplate(override)
		tmpl.Containers, tmpl.InitContainers = o.Containers, o.InitContainers
	}

	now := m.clock.Now().UTC()
	exec := executionRecord{
		Name:       job.Name + "-" + shortHash(idgen.GenerateID(k))[:executionSuffixLen],
		StartTime:  now,
		FinishTime: now.Add(runTime(job)),
		Template:   tmpl,
	}

	m.executions.Set(childKey(k, exec.Name), exec)
	m.trimExecutionsLocked(k)

	return exec.view(job.ARMID(), now), nil
}

// ListJobExecutions returns the job's executions, newest first.
func (m *Mock) ListJobExecutions(_ context.Context, sub, rg, name string) ([]JobExecution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, job, err := m.currentJobLocked(sub, rg, name)
	if err != nil {
		return nil, err
	}

	records := m.sortedExecutionsLocked(k)
	out := make([]JobExecution, 0, len(records))

	for i := range records {
		out = append(out, records[i].view(job.ARMID(), m.clock.Now()))
	}

	return out, nil
}

// GetJobExecution returns one execution of the job.
func (m *Mock) GetJobExecution(_ context.Context, sub, rg, name, execution string) (JobExecution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, job, err := m.currentJobLocked(sub, rg, name)
	if err != nil {
		return JobExecution{}, err
	}

	exec, ok := m.executions.Get(childKey(k, execution))
	if !ok {
		return JobExecution{}, executionNotFound(name, execution)
	}

	return exec.view(job.ARMID(), m.clock.Now()), nil
}

// StopJobExecution stops one execution. A finished one keeps its result.
func (m *Mock) StopJobExecution(_ context.Context, sub, rg, name, execution string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, _, err := m.currentJobLocked(sub, rg, name)
	if err != nil {
		return err
	}

	exec, ok := m.executions.Get(childKey(k, execution))
	if !ok {
		return executionNotFound(name, execution)
	}

	m.stopExecutionLocked(k, &exec)

	return nil
}

// StopJob stops every running execution of the job and returns the ones it
// stopped.
func (m *Mock) StopJob(_ context.Context, sub, rg, name string) ([]JobExecution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, job, err := m.currentJobLocked(sub, rg, name)
	if err != nil {
		return nil, err
	}

	stopped := []JobExecution{}

	records := m.sortedExecutionsLocked(k)
	for i := range records {
		if m.stopExecutionLocked(k, &records[i]) {
			stopped = append(stopped, records[i].view(job.ARMID(), m.clock.Now()))
		}
	}

	return stopped, nil
}

func (m *Mock) stopExecutionLocked(jobKey string, exec *executionRecord) bool {
	now := m.clock.Now().UTC()
	if !exec.running(now) {
		return false
	}

	exec.Stopped = true
	exec.FinishTime = now
	m.executions.Set(childKey(jobKey, exec.Name), *exec)

	return true
}

// currentJobLocked returns the job after recording the scheduled runs that
// came due since it was last looked at.
func (m *Mock) currentJobLocked(sub, rg, name string) (string, *Job, error) {
	k := key(sub, rg, typeJobs, name)

	job, ok := m.jobs.Get(k)
	if !ok {
		return "", nil, jobNotFound(name)
	}

	m.recordDueRunsLocked(k, &job)

	return k, &job, nil
}

// recordDueRunsLocked adds an execution for every time the schedule fired up to
// now. There is no timer: runs are worked out from the clock when a job or its
// executions are used, so nothing has to be stopped on reset.
func (m *Mock) recordDueRunsLocked(k string, job *Job) {
	if job.Configuration.TriggerType != TriggerSchedule || job.Configuration.ScheduleTriggerConfig == nil {
		return
	}

	sched, err := parseSchedule(job.Configuration.ScheduleTriggerConfig.CronExpression)
	if err != nil {
		return
	}

	now := m.clock.Now().UTC()

	// Only the newest runs are kept, so a long gap needs no more than those.
	var due []time.Time

	for at, ok := sched.Next(job.ScheduledThrough, time.UTC); ok && !at.After(now); at, ok = sched.Next(at, time.UTC) {
		if len(due) > executionHistory {
			due = due[1:]
		}

		due = append(due, at)
	}

	if len(due) == 0 {
		return
	}

	for _, at := range due {
		exec := executionRecord{
			Name:       job.Name + "-" + strconv.FormatInt(at.Unix()/int64(time.Minute/time.Second), 10),
			StartTime:  at,
			FinishTime: at.Add(runTime(job)),
			Template:   cloneJobTemplate(&job.Template),
		}
		m.executions.Set(childKey(k, exec.Name), exec)
	}

	job.ScheduledThrough = now
	m.jobs.Set(k, *job)
	m.trimExecutionsLocked(k)
}

// runTime is how long an execution of the job runs. It never exceeds the
// replica timeout.
func runTime(job *Job) time.Duration {
	return min(executionRunTime, time.Duration(job.Configuration.ReplicaTimeout)*time.Second)
}

// trimExecutionsLocked drops the oldest finished executions beyond the history
// limit.
func (m *Mock) trimExecutionsLocked(jobKey string) {
	now := m.clock.Now()
	finished := 0

	records := m.sortedExecutionsLocked(jobKey)
	for i := range records {
		if records[i].running(now) {
			continue
		}

		finished++

		if finished > executionHistory {
			m.executions.Delete(childKey(jobKey, records[i].Name))
		}
	}
}

func (m *Mock) executionKeysLocked(jobKey string) []string {
	var out []string

	for _, k := range m.executions.Keys() {
		if strings.HasPrefix(k, jobKey+"/") {
			out = append(out, k)
		}
	}

	return out
}

// sortedExecutionsLocked returns the job's executions, newest first.
func (m *Mock) sortedExecutionsLocked(jobKey string) []executionRecord {
	keys := m.executionKeysLocked(jobKey)
	out := make([]executionRecord, 0, len(keys))

	for _, k := range keys {
		if exec, ok := m.executions.Get(k); ok {
			out = append(out, exec)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartTime.Equal(out[j].StartTime) {
			return out[i].StartTime.After(out[j].StartTime)
		}

		return out[i].Name < out[j].Name
	})

	return out
}

func executionNotFound(job, execution string) error {
	return cerrors.Newf(cerrors.NotFound, "job execution %q of job %q not found", execution, job)
}

func parseSchedule(expr string) (*cron.Schedule, error) {
	sched, ok := cron.Parse(expr)
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"configuration.scheduleTriggerConfig.cronExpression %q is not a valid cron expression.", expr)
	}

	return sched, nil
}
