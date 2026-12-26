package cloudfunctions

import (
	"context"
	"encoding/json"
	"path"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	// OperationService is the Service of a Cloud Functions operation record.
	OperationService = "cloudfunctions"

	// Gen2OperationPrefix starts the id of every v2 operation. Cloud Run polls
	// its operations at the same path, so the prefix tells whose one is.
	Gen2OperationPrefix = "cf2-"

	verbDelete = "delete"
)

// OperationDetail is the Detail of a Cloud Functions operation record.
type OperationDetail struct {
	Generation Generation `json:"generation"`
	Stages     []string   `json:"stages,omitempty"`
}

// Gen1Result is the Result of a 1st gen create or update: the function and the
// document with the fields FunctionInfo has none for. The Result of a 2nd gen
// one is its document.
type Gen1Result struct {
	Info     driver.FunctionInfo `json:"info"`
	Document json.RawMessage     `json:"document"`
}

// WriteFunctionDocument is Documents.WriteFunctionDocument. As the last step of
// a create or an update it stands for the whole deploy, so it leaves the
// function's operation.
//
//cloudemu:operation lro
//
//nolint:gocritic // hugeParam: the write is a value like every other driver input.
func (m *Mock) WriteFunctionDocument(ctx context.Context, w DocumentWrite) error {
	return m.Documents.WriteFunctionDocument(ctx, w)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) writeFunctionDocumentOperation(ctx context.Context, w DocumentWrite) (opdriver.Start, bool) {
	result := w.Document

	if w.Generation == Gen1 {
		info, err := m.GetFunction(ctx, path.Base(w.Name))
		if err != nil {
			return opdriver.Start{}, false
		}

		if result, err = json.Marshal(Gen1Result{Info: *info, Document: w.Document}); err != nil {
			return opdriver.Start{}, false
		}
	}

	return m.operation(w.Verb, w.Name, OperationDetail{Generation: w.Generation, Stages: w.Stages}, result)
}

// DeleteFunctionDocument is Documents.DeleteFunctionDocument. As the last step
// of a delete it leaves the function's operation.
//
//cloudemu:operation lro
func (m *Mock) DeleteFunctionDocument(ctx context.Context, del DocumentDelete) error {
	return m.Documents.DeleteFunctionDocument(ctx, del)
}

func (m *Mock) deleteFunctionDocumentOperation(_ context.Context, del DocumentDelete) (opdriver.Start, bool) {
	return m.operation(verbDelete, del.Name, OperationDetail{Generation: del.Generation, Stages: del.Stages}, nil)
}

// operation describes the operation that did verb on the function named name.
// A v1 operation is at the root of the API, a v2 one in the function's
// location.
func (m *Mock) operation(verb, name string, detail OperationDetail, result json.RawMessage) (opdriver.Start, bool) {
	raw, err := json.Marshal(detail)
	if err != nil {
		return opdriver.Start{}, false
	}

	parent := path.Dir(path.Dir(name))
	op := "operations/" + idgen.GCPOperationID(m.opts.Clock.Now())

	if detail.Generation == Gen2 {
		op = parent + "/operations/" + Gen2OperationPrefix + path.Base(op)
	}

	return opdriver.Start{
		Name: op, Service: OperationService, Parent: parent, Type: verb, Target: name, Result: result, Detail: raw,
	}, true
}
