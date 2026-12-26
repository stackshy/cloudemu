package composer

import (
	"encoding/json"

	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Composer operation: the resource as the call left it, and
// google.protobuf.Empty after a delete. The metadata is not emulated.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return emptyResponse, nil, nil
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

	return environmentResponseAny(raw), nil, nil
}
