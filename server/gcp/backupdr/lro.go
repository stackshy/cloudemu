package backupdr

import (
	"encoding/json"

	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Backup and DR operation: the resource as the call left it, and
// google.protobuf.Empty after a delete. The metadata is not emulated.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return emptyResponse, nil, nil
	}

	var v bdrdriver.BackupVault

	err = json.Unmarshal(op.Result, &v)
	if err != nil {
		return nil, nil, err
	}

	response, err = json.Marshal(vaultAny{Type: vaultTypeURL, vaultJSON: toVaultJSON(&v)})

	return response, nil, err
}
