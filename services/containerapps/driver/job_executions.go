package driver

import (
	"context"
	"time"
)

// JobExecutions starts, stops and lists the runs of the jobs.
type JobExecutions interface {
	// StartJob starts an execution of the job, whatever its trigger type. override,
	// when set, replaces the containers of the job's template for this run.
	StartJob(
		ctx context.Context, sub, rg, name string, override *JobTemplate,
	) (JobExecution, error)
	// StopJob stops every running execution of the job and returns the ones it
	// stopped.
	StopJob(ctx context.Context, sub, rg, name string) ([]JobExecution, error)
	// StopJobExecution stops one execution. A finished one keeps its result.
	StopJobExecution(ctx context.Context, sub, rg, name, execution string) error
	// ListJobExecutions returns the job's executions, newest first.
	ListJobExecutions(ctx context.Context, sub, rg, name string) ([]JobExecution, error)
	// GetJobExecution returns one execution of the job.
	GetJobExecution(ctx context.Context, sub, rg, name, execution string) (JobExecution, error)
}

// JobExecution is one run of a job. EndTime is zero while it runs.
type JobExecution struct {
	Name      string
	JobID     string
	Status    string
	StartTime time.Time
	EndTime   time.Time
	Template  JobTemplate
}
