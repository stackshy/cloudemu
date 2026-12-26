package privateca

import (
	"encoding/json"

	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
)

// cloneResource returns a deep copy of r so a stored resource is never aliased by
// a value handed back to a caller (which the wire layer would otherwise be free to
// mutate). The Fields raw map's bytes are copied.
func cloneResource(r *pcadriver.Resource) pcadriver.Resource {
	out := *r
	out.Fields = cloneRawMap(r.Fields)

	return out
}

// cloneOperation returns a deep copy of op, including the resource it carries.
func cloneOperation(op *pcadriver.Operation) pcadriver.Operation {
	out := *op

	if op.Resource != nil {
		res := cloneResource(op.Resource)
		out.Resource = &res
	}

	return out
}

// cloneRawMap deep-copies an opaque body passthrough map, copying each
// json.RawMessage's bytes so a mutation of one never aliases the stored copy.
func cloneRawMap(in map[string]json.RawMessage) map[string]json.RawMessage {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[k] = append(json.RawMessage(nil), v...)
	}

	return out
}
