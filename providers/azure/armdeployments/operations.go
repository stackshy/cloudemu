package armdeployments

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const operationService = "Microsoft.Resources"

// The types of the operations deployments start.
const (
	// OperationDeploy is a deployment. The Detail of a failed one is its
	// ErrorDetails.
	OperationDeploy = "deploy"
	OperationDelete = "delete"
	// OperationWhatIf is a preview. Its Result is a driver.WhatIfResult.
	OperationWhatIf = "whatIf"
)

func (*Mock) createOrUpdateDeploymentOperation(_ context.Context, d *driver.Deployment, _ bool) (opdriver.Start, bool) {
	scope := deploymentPath(d.Subscription, d.ResourceGroup, d.Name)
	s := opdriver.ARMStart(scope+"/operationStatuses/op-"+d.CorrelationID, operationService, OperationDeploy, scope)

	if d.ErrorCode == "" {
		return s, true
	}

	details, err := json.Marshal(d.ErrorDetails)
	if err != nil {
		return opdriver.Start{}, false
	}

	s.Err = &opdriver.Error{Code: cerrors.FailedPrecondition, Reason: d.ErrorCode, Message: d.ErrorMessage}
	s.Detail = details

	return s, true
}

func (*Mock) deleteDeploymentOperation(_ context.Context, sub, rg, name string, existed bool) (opdriver.Start, bool) {
	scope := deploymentPath(sub, rg, name)
	s := opdriver.ARMStart(scope+"/operationStatuses/del-"+idgen.UUID(), operationService, OperationDelete, scope)
	s.ResultPath = s.Name // ARM answers a delete with Location only

	return s, existed
}

// deploymentPath is the ARM path of a deployment, at subscription scope when
// rg is empty.
func deploymentPath(sub, rg, name string) string {
	p := "/subscriptions/" + sub
	if rg != "" {
		p += "/resourcegroups/" + rg
	}

	return p + "/providers/" + operationService + "/deployments/" + name
}
