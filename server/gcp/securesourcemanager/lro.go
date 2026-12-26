package securesourcemanager

import (
	"encoding/json"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Secure Source Manager operation: the resource as the call left it, and
// nothing after a delete. The metadata is not emulated.
func (h *Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return nil, nil, nil
	}

	var res ssmdriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	if rt.resource == branchRulesColl {
		raw, bErr := branchRuleJSON(&res)
		if bErr != nil {
			return nil, nil, bErr
		}

		return branchRuleAny(raw), nil, nil
	}

	col := h.collections()[rt.resource]

	raw, err := col.toResourceJSON(&res)
	if err != nil {
		return nil, nil, err
	}

	return col.responseAny(raw), nil, nil
}
