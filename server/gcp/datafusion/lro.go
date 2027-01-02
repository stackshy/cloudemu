package datafusion

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafusion/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const opMetaTypeURL = "type.googleapis.com/google.cloud.datafusion.v1.OperationMetadata"

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a Data
// Fusion operation: the resource as the call left it,
// google.protobuf.Empty after a delete, and the OperationMetadata.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = gcprest.OperationMetadata(opMetaTypeURL, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var res dfdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	raw, err := toInstanceJSON(&res)
	if err != nil {
		return nil, nil, err
	}

	return responseAny(raw), metadata, nil
}
