package composer

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	opMetaTypeURL    = "type.googleapis.com/google.cloud.orchestration.airflow.service.v1.OperationMetadata"
	opStateSucceeded = "SUCCEEDED"
)

// operationMetadataJSON is Composer's own OperationMetadata message.
type operationMetadataJSON struct {
	State         string `json:"state"`
	OperationType string `json:"operationType"`
	Resource      string `json:"resource"`
	CreateTime    string `json:"createTime"`
	EndTime       string `json:"endTime"`
}

func operationMetadata(created time.Time, target, opType string) json.RawMessage {
	if created.IsZero() {
		return nil
	}

	ts := gcprest.FormatTime(created)

	return gcprest.AnyOrNil(operationMetadataJSON{
		State:         opStateSucceeded,
		OperationType: strings.ToUpper(opType),
		Resource:      target,
		CreateTime:    ts,
		EndTime:       ts,
	}, opMetaTypeURL)
}

// MissingMethods implements lro.MethodProvider: Composer's API has
// operations.delete but not operations.cancel.
func (*Handler) MissingMethods() lro.Missing { return lro.NoCancel }

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Composer operation: the resource as the call left it,
// google.protobuf.Empty after a delete, and the OperationMetadata.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = operationMetadata(op.Created, op.Target, op.Type)

	if op.Result == nil {
		return emptyResponse, metadata, nil
	}

	var env cdriver.Environment

	err = json.Unmarshal(op.Result, &env)
	if err != nil {
		return nil, nil, err
	}

	raw, err := toEnvironmentJSON(&env)
	if err != nil {
		return nil, nil, err
	}

	return environmentResponseAny(raw), metadata, nil
}
