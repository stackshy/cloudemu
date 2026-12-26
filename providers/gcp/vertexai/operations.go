package vertexai

import (
	"cmp"
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

// operationService is the Service of the operations Vertex AI records.
const operationService = "vertexai"

// responseName is the field of an operation's response that names the resource.
const responseName = "name"

// rpcInternal is google.rpc.Code INTERNAL.
const rpcInternal = 13

// doneOp records and returns an already-complete operation for the given
// location, carrying the response resource name in its metadata. The operation
// lives under the resource's own project so a caller polls it at its path. An
// operation the store refuses comes back failed.
func (m *Mock) doneOp(location, resourceName string) *driver.Operation {
	parent := "projects/" + m.projectOr(projectOf(resourceName)) + "/locations/" + orLocation(location)
	name := parent + "/operations/" + m.newID()

	op, err := m.recordOp(name, parent, resourceName)
	if err != nil {
		return &driver.Operation{
			Name: name, Done: true, Error: &driver.OperationError{Code: rpcInternal, Message: cerrors.Message(err)},
		}
	}

	return op
}

func (m *Mock) recordOp(name, parent, resourceName string) (*driver.Operation, error) {
	metadata, err := json.Marshal(map[string]any{"target": resourceName})
	if err != nil {
		return nil, err
	}

	rec, err := operations.RecordResult(m.ops, opdriver.Start{
		Name:    name,
		Kind:    opdriver.KindLRO,
		Service: operationService,
		Parent:  parent,
		Target:  resourceName,
		Detail:  metadata,
	}, &map[string]any{responseName: resourceName})
	if err != nil {
		return nil, err
	}

	return toOperation(&rec)
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) (*driver.Operation, error) {
	op := driver.Operation{Name: rec.Name, Done: rec.Done}

	if err := json.Unmarshal(rec.Detail, &op.Metadata); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "operation %s: %v", rec.Name, err)
	}

	if err := json.Unmarshal(rec.Result, &op.Response); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "operation %s: %v", rec.Name, err)
	}

	return &op, nil
}

// GetOperation returns a recorded operation by name.
func (m *Mock) GetOperation(ctx context.Context, name string) (*driver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, operationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec)
}

// ListOperations returns the operations under parent (projects/{p}/locations/{l}),
// oldest first; an empty parent lists every one.
func (m *Mock) ListOperations(ctx context.Context, parent string) ([]driver.Operation, error) {
	recs, err := m.ops.ListOperations(ctx, cmp.Or(parent, "projects"),
		opdriver.Filter{Service: operationService, ParentPrefix: parent == ""})
	if err != nil {
		return nil, err
	}

	out := make([]driver.Operation, 0, len(recs))

	for i := range recs {
		op, err := toOperation(&recs[i])
		if err != nil {
			return nil, err
		}

		out = append(out, *op)
	}

	return out, nil
}
