package backupdr

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const opMetaTypeURL = "type.googleapis.com/google.cloud.backupdr.v1.OperationMetadata"

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Backup and DR operation: the resource as the call left it,
// google.protobuf.Empty after a delete, and the OperationMetadata.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata = gcprest.OperationMetadata(opMetaTypeURL, op.Created, op.Target, op.Type)

	if op.Result == nil {
		return emptyResponse, metadata, nil
	}

	var v bdrdriver.BackupVault

	err = json.Unmarshal(op.Result, &v)
	if err != nil {
		return nil, nil, err
	}

	response, err = json.Marshal(vaultAny{Type: vaultTypeURL, vaultJSON: toVaultJSON(&v)})

	return response, metadata, err
}
