package cloudfunctions

import (
	"context"
	"encoding/json"
	"path"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const verbDelete = "delete"

var _ driver.FunctionDocuments = (*Mock)(nil)

// WriteFunctionDocument is Documents.WriteFunctionDocument. As the last step of
// a create or an update it stands for the whole deploy, so it leaves the
// function's operation.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the write is a value like every other driver input.
func (m *Mock) WriteFunctionDocument(ctx context.Context, w driver.FunctionDocumentWrite) error {
	return m.Documents.WriteFunctionDocument(ctx, w)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) writeFunctionDocumentOperation(ctx context.Context, w driver.FunctionDocumentWrite) (opdriver.Start, bool) {
	result := w.Document

	if w.Generation == driver.FunctionGen1 {
		info, err := m.GetFunction(ctx, path.Base(w.Name))
		if err != nil {
			return opdriver.Start{}, false
		}

		if result, err = json.Marshal(driver.FunctionGen1Result{Info: *info, Document: w.Document}); err != nil {
			return opdriver.Start{}, false
		}
	}

	return m.operation(w.Verb, w.Name, driver.FunctionOperationDetail{Generation: w.Generation, Stages: w.Stages}, result)
}

// DeleteFunctionDocument is Documents.DeleteFunctionDocument. As the last step
// of a delete it leaves the function's operation.
//
//cloudemu:operation lro
func (m *Mock) DeleteFunctionDocument(ctx context.Context, del driver.FunctionDocumentDelete) error {
	return m.Documents.DeleteFunctionDocument(ctx, del)
}

func (m *Mock) deleteFunctionDocumentOperation(_ context.Context, del driver.FunctionDocumentDelete) (opdriver.Start, bool) {
	return m.operation(verbDelete, del.Name, driver.FunctionOperationDetail{Generation: del.Generation, Stages: del.Stages}, nil)
}

// operation describes the operation that did verb on the function named name.
// A v1 operation is at the root of the API, a v2 one in the function's
// location.
func (m *Mock) operation(verb, name string, detail driver.FunctionOperationDetail, result json.RawMessage) (opdriver.Start, bool) {
	raw, err := json.Marshal(detail)
	if err != nil {
		return opdriver.Start{}, false
	}

	parent := path.Dir(path.Dir(name))
	op := "operations/" + idgen.GCPOperationID(m.opts.Clock.Now())

	if detail.Generation == driver.FunctionGen2 {
		op = parent + "/operations/" + driver.FunctionGen2OperationPrefix + path.Base(op)
	}

	return opdriver.Start{
		Name: op, Service: driver.FunctionOperationService, Parent: parent, Type: verb, Target: name, Result: result, Detail: raw,
	}, true
}
