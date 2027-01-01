package securesourcemanager

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

const opMetaTypeURL = "type.googleapis.com/google.cloud.securesourcemanager.v1.OperationMetadata"

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Secure Source Manager operation: the resource as the call left it,
// google.protobuf.Empty after a delete, and the OperationMetadata.
func (h *Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = gcprest.OperationMetadata(opMetaTypeURL, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var res ssmdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	if rt.resource == branchRulesColl {
		raw, bErr := branchRuleJSON(&res)
		if bErr != nil {
			return nil, nil, bErr
		}

		return branchRuleAny(raw), metadata, nil
	}

	col := h.collections()[rt.resource]

	raw, err := col.toResourceJSON(&res)
	if err != nil {
		return nil, nil, err
	}

	return col.responseAny(raw), metadata, nil
}
