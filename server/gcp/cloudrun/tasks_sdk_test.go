package cloudrun_test

import (
	"net/http"
	"testing"

	"google.golang.org/api/run/v2"
)

// TestSDKTaskOfAnotherExecutionNotFound: a task is read under its own execution
// only.
func TestSDKTaskOfAnotherExecutionNotFound(t *testing.T) {
	svc := newRun(t, nil)
	jobs := svc.Projects.Locations.Jobs

	if _, err := jobs.Create(parent, jobWith(1, 0, "img")).JobId("batch").Do(); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if _, err := jobs.Run(parent+"/jobs/batch", &run.GoogleCloudRunV2RunJobRequest{}).Do(); err != nil {
			t.Fatal(err)
		}
	}

	all, err := jobs.Executions.List(parent + "/jobs/batch").Do()
	if err != nil || len(all.Executions) != 2 {
		t.Fatalf("executions = %v, %v", all, err)
	}

	mine, other := all.Executions[0].Name, lastSeg(all.Executions[1].Name)+"-0"

	if _, err = jobs.Executions.Tasks.Get(mine + "/tasks/" + lastSeg(mine) + "-0").Do(); err != nil {
		t.Fatalf("own task: %v", err)
	}

	_, err = jobs.Executions.Tasks.Get(mine + "/tasks/" + other).Do()
	wantAPIError(t, err, http.StatusNotFound, `task "`+other+`" not found`)
}
