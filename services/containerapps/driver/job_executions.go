package driver

import "time"

// JobExecution is one run of a job. EndTime is zero while it runs.
type JobExecution struct {
	Name      string
	JobID     string
	Status    string
	StartTime time.Time
	EndTime   time.Time
	Template  JobTemplate
}
