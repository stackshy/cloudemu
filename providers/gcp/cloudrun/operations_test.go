package cloudrun

import (
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const opParent = "projects/p1/locations/europe-west4"

func opServiceConfig() driver.ServiceConfig {
	cfg := svcCfg()
	cfg.Project, cfg.Location = "p1", "europe-west4"

	return cfg
}

func checkStart(t *testing.T, start opdriver.Start, ok bool, verb, target string) {
	t.Helper()

	if !ok || start.Service != driver.OperationService || start.Parent != opParent || start.Type != verb ||
		start.Target != opParent+target || !strings.HasPrefix(start.Name, opParent+"/operations/") {
		t.Errorf("start = %+v, %v; want verb %s on %s%s", start, ok, verb, opParent, target)
	}
}

func TestCreateServiceOperation(t *testing.T) {
	m := newMock(t, nil)
	cfg := opServiceConfig()

	svc, err := m.CreateService(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	start, ok := m.createServiceOperation(t.Context(), cfg, svc)
	checkStart(t, start, ok, "create", "/services/web")

	var got driver.Service
	if err := json.Unmarshal(start.Result, &got); err != nil || got.UID != svc.UID {
		t.Errorf("result = %s, %v; want service %s", start.Result, err, svc.UID)
	}

	start, ok = m.updateServiceOperation(t.Context(), cfg, svc)
	checkStart(t, start, ok, "update", "/services/web")

	start, ok = m.deleteServiceWithOptionsOperation(t.Context(), "web", driver.DeleteOptions{}, svc)
	checkStart(t, start, ok, "delete", "/services/web")
}

func TestFunctionOwnedServiceHasNoOperation(t *testing.T) {
	m := newMock(t, nil)
	cfg := opServiceConfig()
	cfg.FunctionDeploy = true

	svc, err := m.CreateService(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	if start, ok := m.createServiceOperation(t.Context(), cfg, svc); ok {
		t.Errorf("a function deploy left the operation %+v", start)
	}

	cfg.FunctionDeploy = false
	start, ok := m.updateServiceOperation(t.Context(), cfg, svc)
	checkStart(t, start, ok, "update", "/services/web")
}

func TestDeleteRevisionWithOptions(t *testing.T) {
	m := newMock(t, nil)
	cfg := opServiceConfig()

	first, err := m.CreateService(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	cfg.Containers[0].Image = "gcr.io/demo/web:v2"

	if _, err := m.UpdateService(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}

	old := first.LatestReadyRevision

	if _, err := m.DeleteRevisionWithOptions(t.Context(), old, driver.DeleteOptions{Etag: "stale"}); !cerrors.IsFailedPrecondition(err) &&
		!cerrors.IsAlreadyExists(err) && err == nil {
		t.Error("a stale etag deleted the revision")
	}

	if _, err := m.DeleteRevisionWithOptions(t.Context(), old, driver.DeleteOptions{ValidateOnly: true}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetRevision(t.Context(), old); err != nil {
		t.Fatalf("validate-only deleted the revision: %v", err)
	}

	rev, err := m.DeleteRevisionWithOptions(t.Context(), old, driver.DeleteOptions{})
	if err != nil {
		t.Fatal(err)
	}

	start, ok := m.deleteRevisionWithOptionsOperation(t.Context(), old, driver.DeleteOptions{}, rev)
	checkStart(t, start, ok, "delete", "/services/web/revisions/"+old)

	if _, err := m.GetRevision(t.Context(), old); !cerrors.IsNotFound(err) {
		t.Errorf("get after delete = %v, want not found", err)
	}
}

func TestJobOperations(t *testing.T) {
	m := newMock(t, nil)
	cfg := driver.JobConfig{
		Name: "batch", Project: "p1", Location: "europe-west4",
		Containers: []driver.Container{{Image: "gcr.io/demo/batch:v1"}},
	}

	job, err := m.CreateJob(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	start, ok := m.createJobOperation(t.Context(), cfg, job)
	checkStart(t, start, ok, "create", "/jobs/batch")

	start, ok = m.updateJobOperation(t.Context(), cfg, job)
	checkStart(t, start, ok, "update", "/jobs/batch")

	exec, err := m.RunJob(t.Context(), "batch")
	if err != nil {
		t.Fatal(err)
	}

	target := "/jobs/batch/executions/" + exec.Name

	start, ok = m.runJobOperation(t.Context(), "batch", exec)
	checkStart(t, start, ok, "run", target)

	start, ok = m.runJobWithOptionsOperation(t.Context(), "batch", driver.RunOptions{}, exec)
	checkStart(t, start, ok, "run", target)

	start, ok = m.cancelExecutionOperation(t.Context(), exec.Name, exec)
	checkStart(t, start, ok, "cancel", target)

	start, ok = m.deleteExecutionOperation(t.Context(), exec.Name, exec)
	checkStart(t, start, ok, "delete", target)

	start, ok = m.deleteJobWithOptionsOperation(t.Context(), "batch", driver.DeleteOptions{}, job)
	checkStart(t, start, ok, "delete", "/jobs/batch")
}
