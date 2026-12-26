package privateca

import (
	"encoding/json"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
)

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Certificate Authority Service operation: the resource as the call left it,
// and nothing after a delete. The metadata is not emulated.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Result == nil {
		return nil, nil, nil
	}

	var res pcadriver.Resource

	err = json.Unmarshal(op.Result, &res)
	if err != nil {
		return nil, nil, err
	}

	rt, _ := parseRoute("/v1/" + op.Target)
	m := metas()[rt.coll]

	raw, err := m.toResourceJSON(&res)
	if err != nil {
		return nil, nil, err
	}

	return m.responseAny(raw), nil, nil
}
