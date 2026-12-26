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
	verbCreate = "create"
	verbUpdate = "update"
	verbDelete = "delete"
)

// The describe functions of the methods marked //cloudemu:operation. A 1st gen
// function has the operation on the metadata write that ends its deploy.

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createGen2FunctionOperation(
	_ context.Context, _ string, _ driver.Gen2Function, out *driver.Gen2Function,
) (opdriver.Start, bool) {
	return m.gen2Operation(verbCreate, out, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateGen2FunctionOperation(
	_ context.Context, _ string, _ driver.Gen2Function, _ []string, out *driver.Gen2Function,
) (opdriver.Start, bool) {
	return m.gen2Operation(verbUpdate, out, out)
}

func (m *Mock) deleteGen2FunctionOperation(_ context.Context, _ string, out *driver.Gen2Function) (opdriver.Start, bool) {
	return m.gen2Operation(verbDelete, out, nil)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putGen1MetadataOperation(ctx context.Context, name string, _ driver.Gen1Metadata) (opdriver.Start, bool) {
	return m.gen1Operation(ctx, verbCreate, name)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) bumpGen1MetadataOperation(
	ctx context.Context, name string, _ driver.Gen1Metadata, _ []string,
) (opdriver.Start, bool) {
	return m.gen1Operation(ctx, verbUpdate, name)
}

func (m *Mock) deleteGen1MetadataOperation(_ context.Context, name string) (opdriver.Start, bool) {
	return m.operation(verbDelete, name, driver.FunctionOperationDetail{Generation: driver.FunctionGen1}, nil)
}

// gen2Operation describes a deploy or delete of fn. gcloud draws its progress
// from the stages and fails on an operation that has none.
func (m *Mock) gen2Operation(verb string, fn, out *driver.Gen2Function) (opdriver.Start, bool) {
	stages := []string{"BUILD", "SERVICE"}
	if fn.EventTrigger != nil {
		stages = append(stages, "TRIGGER")
	}

	var result json.RawMessage

	if out != nil {
		var err error
		if result, err = json.Marshal(out); err != nil {
			return opdriver.Start{}, false
		}
	}

	return m.operation(verb, fn.Name, driver.FunctionOperationDetail{Generation: driver.FunctionGen2, Stages: stages}, result)
}

func (m *Mock) gen1Operation(ctx context.Context, verb, name string) (opdriver.Start, bool) {
	info, err := m.GetFunction(ctx, path.Base(name))
	if err != nil {
		return opdriver.Start{}, false
	}

	meta, err := m.Gen1Metadata(ctx, name)
	if err != nil {
		return opdriver.Start{}, false
	}

	result, err := json.Marshal(driver.FunctionGen1Result{Info: *info, Metadata: *meta})
	if err != nil {
		return opdriver.Start{}, false
	}

	return m.operation(verb, name, driver.FunctionOperationDetail{Generation: driver.FunctionGen1}, result)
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
