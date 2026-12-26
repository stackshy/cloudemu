package resourcemanager

import (
	"context"
	"encoding/json"
	"fmt"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const opIDBase = 1000000000

// RecordOperation stores a completed operation and returns its resource name.
//
//cloudemu:nointercept records the outcome of an intercepted project write; no Resource Manager operation
func (m *Mock) RecordOperation(_ context.Context, op driver.Operation) string {
	start, ok := projectOperation(op.Kind, op.Project)
	if !ok {
		return ""
	}

	start.Kind = opdriver.KindLRO

	rec, err := m.ops.Record(start)
	if err != nil {
		return ""
	}

	return rec.Name
}

// GetOperation returns a recorded operation by resource name.
func (m *Mock) GetOperation(ctx context.Context, name string) (driver.Operation, error) {
	rec, err := opdriver.ServiceOperation(ctx, m.ops, driver.OperationService, name)
	if err != nil {
		return driver.Operation{}, err
	}

	op := driver.Operation{Kind: rec.Type, Project: &driver.Project{}}
	if err := json.Unmarshal(rec.Result, op.Project); err != nil {
		return driver.Operation{}, fmt.Errorf("resourcemanager: operation %s: %w", name, err)
	}

	return op, nil
}

// The describe functions of the methods marked //cloudemu:operation.

func (*Mock) createProjectOperation(
	_ context.Context, in *driver.CreateProjectInput, out *driver.Project,
) (opdriver.Start, bool) {
	if in.OperationKind != "" {
		return projectOperation(in.OperationKind, out)
	}

	return projectOperation(driver.OperationCreate, out)
}

func (*Mock) updateProjectOperation(
	_ context.Context, _ string, _ *driver.UpdateProjectInput, out *driver.Project,
) (opdriver.Start, bool) {
	return projectOperation(driver.OperationUpdate, out)
}

func (*Mock) moveProjectOperation(_ context.Context, _ string, _ driver.ResourceID, out *driver.Project) (opdriver.Start, bool) {
	return projectOperation(driver.OperationMove, out)
}

func (*Mock) deleteProjectOperation(_ context.Context, _ string, out *driver.Project) (opdriver.Start, bool) {
	return projectOperation(driver.OperationDelete, out)
}

func (*Mock) undeleteProjectOperation(_ context.Context, _ string, out *driver.Project) (opdriver.Start, bool) {
	return projectOperation(driver.OperationUndelete, out)
}

// projectOperation describes the operation of kind that left p.
func projectOperation(kind string, p *driver.Project) (opdriver.Start, bool) {
	result, err := json.Marshal(p)
	if err != nil {
		return opdriver.Start{}, false
	}

	return opdriver.Start{
		Name:     "operations/" + kind + "." + nextNumber(opIDBase),
		Service:  driver.OperationService,
		Type:     kind,
		Target:   "projects/" + p.ID,
		TargetID: p.Number,
		Result:   result,
	}, true
}
