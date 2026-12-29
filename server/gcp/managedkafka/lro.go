package managedkafka

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// metadataAPIVersion is OperationMetadata.apiVersion.
const metadataAPIVersion = "v1"

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Managed Kafka operation: the cluster as the call left it, and
// google.protobuf.Empty after a delete.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata, err = operationMetadata(&mkdriver.Operation{
		TargetName: op.Target, Type: op.Type, APIVersion: metadataAPIVersion, CreateTime: op.Created, EndTime: op.Ended,
	})
	if err != nil {
		return nil, nil, err
	}

	if op.Result == nil {
		response, err = gcprest.TypedAny(struct{}{}, emptyTypeURL)

		return response, metadata, err
	}

	var c mkdriver.Cluster

	err = json.Unmarshal(op.Result, &c)
	if err != nil {
		return nil, nil, err
	}

	response, err = gcprest.TypedAny(fromDriverCluster(&c), clusterTypeURL)

	return response, metadata, err
}
