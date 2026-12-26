package vpcaccess

import (
	"encoding/json"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Serverless VPC Access operation: the resource as the call left it, and
// nothing after a delete. The metadata is not emulated.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return nil, nil, nil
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

	return responseAny(raw), nil, nil
}
