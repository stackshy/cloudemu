package clouddeploy

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cdriver "github.com/stackshy/cloudemu/v2/services/clouddeploy/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const opMetaTypeURL = "type.googleapis.com/google.cloud.clouddeploy.v1.OperationMetadata"

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Cloud Deploy operation: the resource as the call left it,
// google.protobuf.Empty after a delete, and the OperationMetadata.
func (h *Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = gcprest.OperationMetadata(opMetaTypeURL, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var res cdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	col := h.collections()[rt.resource]

	raw, err := col.toResourceJSON(&res)
	if err != nil {
		return nil, nil, err
	}

	return col.responseAny(raw), metadata, nil
}
