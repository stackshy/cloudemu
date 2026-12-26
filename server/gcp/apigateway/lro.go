package apigateway

import (
	"encoding/json"

	agdriver "github.com/stackshy/cloudemu/v2/services/apigatewaygcp/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of an API
// Gateway operation: the resource as the call left it, and nothing after a
// delete. The metadata is not emulated.
func (h *Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return nil, nil, nil
	}

	var res agdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	response, err = h.operationResponse(apiV1, op.Target, &res)

	return response, nil, err
}

// operationResponse is the Any of the resource at target, in the proto package
// of the version the client polls.
func (h *Handler) operationResponse(version, target string, res *agdriver.Resource) (json.RawMessage, error) {
	rt, _ := parseRoute("/v1/" + target)
	col := h.collections()[rt.level]

	raw, err := col.toResourceJSON(res)
	if err != nil {
		return nil, err
	}

	return col.responseAny(version, raw), nil
}
