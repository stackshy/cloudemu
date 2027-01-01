package workflows

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	wdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

const opMetaTypeURL = "type.googleapis.com/google.cloud.workflows.v1.OperationMetadata"

// MissingMethods implements lro.MethodProvider: Workflows' API has
// operations.delete but not operations.cancel.
func (*Handler) MissingMethods() lro.Missing { return lro.NoCancel }

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Workflows operation: the resource as the call left it,
// google.protobuf.Empty after a delete, and the OperationMetadata.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = gcprest.OperationMetadata(opMetaTypeURL, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var res wdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	raw, err := toResourceJSON(&res)
	if err != nil {
		return nil, nil, err
	}

	return responseAny(raw), metadata, nil
}
