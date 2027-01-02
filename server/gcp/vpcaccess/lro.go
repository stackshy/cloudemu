package vpcaccess

import (
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

const (
	opMetaTypeURL          = "type.googleapis.com/google.cloud.vpcaccess.v1.OperationMetadata"
	connectorsMethodPrefix = "google.cloud.vpcaccess.v1.Connectors."
)

// operationMetadataJSON is Serverless VPC Access's own OperationMetadata
// message: it names the method that ran instead of a verb.
type operationMetadataJSON struct {
	Method     string `json:"method"`
	CreateTime string `json:"createTime"`
	EndTime    string `json:"endTime"`
	Target     string `json:"target"`
}

func operationMetadata(created time.Time, target, opType string) json.RawMessage {
	if created.IsZero() {
		return nil
	}

	ts := gcprest.FormatTime(created)

	return gcprest.AnyOrNil(operationMetadataJSON{
		Method:     connectorsMethodPrefix + connectorMethod(opType),
		CreateTime: ts,
		EndTime:    ts,
		Target:     target,
	}, opMetaTypeURL)
}

func connectorMethod(opType string) string {
	switch opType {
	case "create":
		return "CreateConnector"
	case "update":
		return "UpdateConnector"
	default:
		return "DeleteConnector"
	}
}

// MissingMethods implements lro.MethodProvider: Serverless VPC Access's API has
// neither operations.cancel nor operations.delete.
func (*Handler) MissingMethods() lro.Missing { return lro.NoCancel | lro.NoDelete }

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Serverless VPC Access operation: the resource as the call left it,
// google.protobuf.Empty after a delete, and the OperationMetadata.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = operationMetadata(op.Created, op.Target, op.Type)

	if op.Result == nil {
		return gcprest.EmptyAny(), metadata, nil
	}

	var res vpcdriver.Resource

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
