package armdeployments

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const operationService = "Microsoft.Resources"

// The types of the operations deployments start.
const (
	// OperationDeploy is a deployment. The Detail of a failed one is its
	// ErrorDetails.
	OperationDeploy = "deploy"
	OperationDelete = "delete"
	// OperationWhatIf is a preview. Its Result is a WhatIfResult.
	OperationWhatIf = "whatIf"
)

// PutDeployment is Put for a deployment that just ran.
//
//cloudemu:operation arm
func (m *Mock) PutDeployment(_ context.Context, d *Deployment) (existed bool, err error) {
	return m.Put(d), nil
}

// DeleteDeployment is Delete for a client's delete.
//
//cloudemu:operation arm
func (m *Mock) DeleteDeployment(_ context.Context, sub, rg, name string) (existed bool, err error) {
	return m.Delete(sub, rg, name), nil
}

// RecordWhatIf takes the finished preview of the deployment at scope, its ARM
// path. A preview changes nothing, so only its operation keeps the result.
//
//cloudemu:operation arm
func (*Mock) RecordWhatIf(_ context.Context, _ string, res WhatIfResult) (*WhatIfResult, error) {
	return &res, nil
}

func (*Mock) putDeploymentOperation(_ context.Context, d *Deployment, _ bool) (opdriver.Start, bool) {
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

func (*Mock) recordWhatIfOperation(_ context.Context, scope string, _ WhatIfResult, out *WhatIfResult) (opdriver.Start, bool) {
	result, err := json.Marshal(out)
	if err != nil {
		return opdriver.Start{}, false
	}

	s := opdriver.ARMStart(scope+"/whatIfOperationResults/"+idgen.UUID(), operationService, OperationWhatIf, scope)
	s.ResultPath = s.Name
	s.Result = result

	return s, true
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

// defaultRecords caps the operation records NewDefault keeps.
const defaultRecords = 1000

// NewDefault returns the store of a server that was wired without one. Its
// calls start operations as the provider's do.
func NewDefault() *API {
	o := config.NewOptions()
	records := operations.New(o.Clock, operations.Limits{Total: defaultRecords})

	return NewAPI(New(), intercept.New(o, "azure", intercept.WithOperations(records)), "armdeployments")
}
