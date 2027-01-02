package cloudrun

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	verbCreate = "create"
	verbUpdate = "update"
	verbDelete = "delete"
	verbRun    = "run"
	verbCancel = "cancel"
)

// The describe functions of the methods marked //cloudemu:operation. Target is
// the resource the operation works on and Result the driver value the call
// returned. DeleteJob, DeleteService and DeleteRevision return no value to
// report, so only their WithOptions forms leave a record.

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createJobOperation(_ context.Context, _ driver.JobConfig, out *driver.Job) (opdriver.Start, bool) {
	return m.jobOperation(verbCreate, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateJobOperation(_ context.Context, _ driver.JobConfig, out *driver.Job) (opdriver.Start, bool) {
	return m.jobOperation(verbUpdate, out)
}

func (m *Mock) deleteJobWithOptionsOperation(
	_ context.Context, _ string, _ driver.DeleteOptions, out *driver.Job,
) (opdriver.Start, bool) {
	return m.jobOperation(verbDelete, out)
}

func (m *Mock) runJobOperation(_ context.Context, _ string, out *driver.Execution) (opdriver.Start, bool) {
	return m.executionOperation(verbRun, out)
}

func (m *Mock) runJobWithOptionsOperation(
	_ context.Context, _ string, _ driver.RunOptions, out *driver.Execution,
) (opdriver.Start, bool) {
	return m.executionOperation(verbRun, out)
}

func (m *Mock) cancelExecutionOperation(_ context.Context, _ string, out *driver.Execution) (opdriver.Start, bool) {
	return m.executionOperation(verbCancel, out)
}

func (m *Mock) cancelExecutionWithOptionsOperation(
	_ context.Context, _ string, _ driver.CancelOptions, out *driver.Execution,
) (opdriver.Start, bool) {
	return m.executionOperation(verbCancel, out)
}

func (m *Mock) deleteExecutionOperation(_ context.Context, _ string, out *driver.Execution) (opdriver.Start, bool) {
	return m.executionOperation(verbDelete, out)
}

func (m *Mock) deleteExecutionWithOptionsOperation(
	_ context.Context, _ string, _ driver.DeleteOptions, out *driver.Execution,
) (opdriver.Start, bool) {
	return m.executionOperation(verbDelete, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createServiceOperation(_ context.Context, cfg driver.ServiceConfig, out *driver.Service) (opdriver.Start, bool) {
	return m.serviceOperation(verbCreate, &cfg, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateServiceOperation(_ context.Context, cfg driver.ServiceConfig, out *driver.Service) (opdriver.Start, bool) {
	return m.serviceOperation(verbUpdate, &cfg, out)
}

func (m *Mock) deleteServiceWithOptionsOperation(
	_ context.Context, _ string, _ driver.DeleteOptions, out *driver.Service,
) (opdriver.Start, bool) {
	return m.serviceOperation(verbDelete, &driver.ServiceConfig{}, out)
}

func (m *Mock) deleteRevisionWithOptionsOperation(
	_ context.Context, _ string, _ driver.DeleteOptions, out *driver.Revision,
) (opdriver.Start, bool) {
	return m.operation(verbDelete, out.Project, out.Location, "/services/"+out.Service+"/revisions/"+out.Name, out)
}

func (m *Mock) jobOperation(verb string, job *driver.Job) (opdriver.Start, bool) {
	return m.operation(verb, job.Project, job.Location, "/jobs/"+job.Name, job)
}

// serviceOperation is false for the service Cloud Functions deploys: GCP shows
// only the function's operation.
func (m *Mock) serviceOperation(verb string, cfg *driver.ServiceConfig, svc *driver.Service) (opdriver.Start, bool) {
	if cfg.FunctionDeploy {
		return opdriver.Start{}, false
	}

	return m.operation(verb, svc.Project, svc.Location, "/services/"+svc.Name, svc)
}

func (m *Mock) executionOperation(verb string, exec *driver.Execution) (opdriver.Start, bool) {
	return m.operation(verb, exec.Project, exec.Location, "/jobs/"+exec.JobName+"/executions/"+exec.Name, exec)
}

// operation describes the operation that did verb on the resource at path
// below its location. A resource made without a project or location is in the
// provider's.
func (m *Mock) operation(verb, project, location, path string, result any) (opdriver.Start, bool) {
	raw, err := json.Marshal(result)
	if err != nil {
		return opdriver.Start{}, false
	}

	parent := "projects/" + cmp.Or(project, m.opts.ProjectID) + "/locations/" + regionOrDefault(location)

	return opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: driver.OperationService,
		Parent:  parent,
		Type:    verb,
		Target:  parent + path,
		Result:  raw,
	}, true
}
