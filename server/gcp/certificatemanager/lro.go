package certificatemanager

import (
	"encoding/json"

	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Certificate Manager operation: the resource as the call left it, and nothing
// after a delete. The metadata is not emulated.
func (h *Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return nil, nil, nil
	}

	var res cmdriver.Resource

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

	return col.responseAny(raw), nil, nil
}
