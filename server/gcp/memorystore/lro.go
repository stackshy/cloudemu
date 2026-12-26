package memorystore

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The Any type URLs of a Memorystore operation. The gapic Wait unpacks the
// response by its type.
const (
	instanceTypeURL = "type.googleapis.com/google.cloud.redis.v1.Instance"
	opMetaTypeURL   = "type.googleapis.com/google.cloud.redis.v1.OperationMetadata"
)

// OperationRenderer renders the messages of a Memorystore operation.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer. The response is the
// instance, or google.protobuf.Empty after a delete.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = operationMetadata(op)

	if op.Result == nil {
		return opmeta.Empty(), metadata, nil
	}

	var info cachedriver.CacheInfo

	err = json.Unmarshal(op.Result, &info)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	response, err = gcprest.TypedAny(toInstanceJSON(rt.project, rt.location, rt.name, &info), instanceTypeURL)

	return response, metadata, err
}

func operationMetadata(op *opdriver.Operation) json.RawMessage {
	return opmeta.Metadata(opMetaTypeURL, op.Ended, op.Target, op.Type)
}

// writeInstanceOperation answers a finished call with its operation, which
// carries the instance.
//
//nolint:gocritic // instanceJSON is the response value, encoded once per operation.
func writeInstanceOperation(w http.ResponseWriter, r *http.Request, inst instanceJSON) {
	opmeta.WriteRecorded(w, r, opmeta.Response(inst, instanceTypeURL), operationMetadata)
}
