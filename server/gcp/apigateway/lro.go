package apigateway

import (
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	agdriver "github.com/stackshy/cloudemu/v2/services/apigatewaygcp/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of an API
// Gateway operation: the resource as the call left it, google.protobuf.Empty
// after a delete, and the OperationMetadata.
func (h *Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = operationMetadata(apiV1, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var res agdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	response, err = h.operationResponse(apiV1, op.Target, &res)

	return response, metadata, err
}

func operationMetadata(version string, created time.Time, target, verb string) json.RawMessage {
	return gcprest.VersionedOperationMetadata(
		"type.googleapis.com/google.cloud.apigateway."+version+".OperationMetadata",
		version, created, target, verb)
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
