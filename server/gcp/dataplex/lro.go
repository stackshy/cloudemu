package dataplex

import (
	"encoding/json"

	dpdriver "github.com/stackshy/cloudemu/v2/services/dataplex/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Dataplex operation: the resource as the call left it, and
// google.protobuf.Empty after a delete. The metadata is not emulated.
func (h *Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return emptyResponse, nil, nil
	}

	var res dpdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	lvl := h.levels()[rt.level]

	raw, err := renderResource(&rt, lvl, &res)
	if err != nil {
		return nil, nil, err
	}

	return responseAny(raw, lvl.typeURL), nil, nil
}
