package scheduler_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/scheduler/driver"
)

func TestRefusals(t *testing.T) {
	const name = "projects/p/locations/l/jobs/j"

	m := newMock()
	refusal := func(row, message string, call func() (*driver.Job, error)) drivertest.Refusal {
		return drivertest.Refusal{Name: row, Reason: "invalidArgument", Message: message, Call: func() error {
			_, err := call()

			return err
		}}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		refusal("no target", "exactly one of httpTarget, pubsubTarget, appEngineHttpTarget must be set", func() (*driver.Job, error) {
			return m.CreateJob(t.Context(), driver.JobConfig{Name: name, Schedule: "* * * * *"})
		}),
		refusal("no id", "jobId is required", func() (*driver.Job, error) {
			return m.CreateJob(t.Context(), httpCfg("projects/p/locations/l/jobs/"))
		}),
		refusal("method", "invalid httpTarget.httpMethod", func() (*driver.Job, error) {
			return m.CreateJob(t.Context(), driver.JobConfig{Name: name, HTTPTarget: &driver.HTTPTarget{HTTPMethod: "BAD"}})
		}),
		refusal("patched method", "invalid appEngineHttpTarget.httpMethod", func() (*driver.Job, error) {
			return m.PatchJob(t.Context(), driver.JobConfig{
				Name: name, AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{HTTPMethod: "BAD"},
			}, nil)
		}),
	})
}

func TestMethodDefaultsToPost(t *testing.T) {
	cfg := httpCfg("projects/p/locations/l/jobs/j")
	cfg.HTTPTarget.HTTPMethod = ""

	job, err := newMock().CreateJob(t.Context(), cfg)
	if err != nil || job.HTTPTarget.HTTPMethod != "POST" {
		t.Errorf("CreateJob = %+v, %v; want method POST", job, err)
	}
}
