package resourcemanager

import (
	"context"
	"encoding/json"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const opIDBase = 1000000000

// The describe functions of the methods marked //cloudemu:operation.

func (*Mock) createProjectOperation(
	_ context.Context, in *driver.CreateProjectInput, out *driver.Project,
) (opdriver.Start, bool) {
	if in.OperationType != "" {
		return projectOperation(in.OperationType, out)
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

// projectOperation describes the operation of type opType that left p.
func projectOperation(opType string, p *driver.Project) (opdriver.Start, bool) {
	result, err := json.Marshal(p)
	if err != nil {
		return opdriver.Start{}, false
	}

	return opdriver.Start{
		Name:     "operations/" + opType + "." + nextNumber(opIDBase),
		Service:  driver.OperationService,
		Type:     opType,
		Target:   "projects/" + p.ID,
		TargetID: p.Number,
		Result:   result,
	}, true
}
