package vpcaccess

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

// maxBodyBytes caps a decoded request body.
const maxBodyBytes = 8 << 20

// outputKeys are the computed / output-only body keys CloudEmu populates itself.
// They are stripped from an incoming request body so a caller cannot pin them,
// and re-injected from the stored connector on every read. The
// driver owns state, connectedProjects and the defaulted fields, which
// round-trip as stored values. The real Connector resource carries no
// timestamps, so only `name` is injected/stripped.
//
//nolint:gochecknoglobals // immutable lookup set
var outputKeys = map[string]bool{
	"name": true,
}

// operationJSON mirrors google.longrunning.Operation. Mutating ops complete
// inline, so `done` is always true; `response` carries the resulting connector
// (an Any for create/patch, absent for delete).
type operationJSON struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Response json.RawMessage `json:"response,omitempty"`
}

// jsonName returns the JSON name of a connector field given in either form
// protobuf JSON and field masks accept, min_instances or minInstances. Any
// other name is returned as it came.
func jsonName(name string) string {
	switch name {
	case "ip_cidr_range":
		return "ipCidrRange"
	case "machine_type":
		return "machineType"
	case "min_instances":
		return "minInstances"
	case "max_instances":
		return "maxInstances"
	case "min_throughput":
		return "minThroughput"
	case "max_throughput":
		return "maxThroughput"
	case "connected_projects":
		return "connectedProjects"
	case "project_id":
		return "projectId"
	default:
		return name
	}
}

// renameSubnetFields gives the members of a subnet message their JSON names. A
// value that is not an object is left for the driver to refuse.
func renameSubnetFields(raw json.RawMessage) json.RawMessage {
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil || in == nil {
		return raw
	}

	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[jsonName(k)] = v
	}

	renamed, err := json.Marshal(out)
	if err != nil {
		return raw
	}

	return renamed
}

// decodeBody reads the request body once, normalizes integer enums to their
// canonical names, and returns the caller-supplied fields under their JSON names
// with the output-only keys stripped. The trailing segment of any body `name` is returned so a create
// can fall back to it when the connectorId query param is absent.
func decodeBody(w http.ResponseWriter, r *http.Request) (fields map[string]json.RawMessage, bodyName string, ok bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "reading request body: "+err.Error())
		return nil, "", false
	}

	all := map[string]json.RawMessage{}

	if len(raw) > 0 {
		if err := json.Unmarshal(normalizeEnumNumbers(raw), &all); err != nil {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed JSON body: "+err.Error())
			return nil, "", false
		}
	}

	if n, has := all["name"]; has {
		_ = json.Unmarshal(n, &bodyName)
	}

	out := make(map[string]json.RawMessage, len(all))

	for k, v := range all {
		k = jsonName(k)
		if outputKeys[k] {
			continue
		}

		out[k] = v
	}

	if v, has := out["subnet"]; has {
		out["subnet"] = renameSubnetFields(v)
	}

	return out, bodyName, true
}

// toResourceJSON renders a driver connector as vpcaccess/v1 wire JSON, merging
// the stored connector fields with the computed `name` output field. The real
// Connector resource carries no createTime/updateTime, so none are injected.
func toResourceJSON(r *vpcdriver.Resource) (json.RawMessage, error) {
	// r.Fields is populated from the request body. Guard the raw field count
	// against a cap that leaves headroom for the injected computed fields. There
	// is no runtime arithmetic on the request-derived value, so nothing for an
	// overflow check to flag, and the guard bounds the allocation. The map still
	// grows to hold every entry; this only sizes the initial hint.
	const maxResourceFields = 10000

	capHint := len(r.Fields)
	if capHint > maxResourceFields-minComputedFields {
		capHint = maxResourceFields - minComputedFields
	}

	m := make(map[string]json.RawMessage, capHint)
	for k, v := range r.Fields {
		m[k] = v
	}

	if err := putJSON(m, "name", resourceName(r.Project, r.Location, r.ID)); err != nil {
		return nil, err
	}

	return json.Marshal(m)
}

// responseAny wraps a connector JSON object as a google.protobuf.Any (adding the
// "@type" discriminator), the shape a completed operation's `response` carries.
func responseAny(resourceJSON json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(resourceJSON, &fields) != nil {
		return nil
	}

	fields["@type"] = json.RawMessage(`"` + connectorTypeURL + `"`)

	out, err := json.Marshal(fields)
	if err != nil {
		return nil
	}

	return out
}

// writeConnector renders a driver connector as vpcaccess/v1 wire JSON.
func writeConnector(w http.ResponseWriter, res *vpcdriver.Resource) {
	raw, err := toResourceJSON(res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// writeResourceOperation writes a completed operation carrying the connector as
// its Any-typed response (create/patch).
func (h *Handler) writeResourceOperation(w http.ResponseWriter, op *vpcdriver.Operation, res *vpcdriver.Resource) {
	raw, err := toResourceJSON(res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.doneOperation(op.Name, responseAny(raw)))
}

// doneOperation builds a completed google.longrunning.Operation and records it
// with the shared LRO poller (a no-op on a nil registry) so a client polling the
// returned name resolves the same done operation (with its response).
func (h *Handler) doneOperation(name string, resp json.RawMessage) operationJSON {
	if h.ops != nil {
		h.ops.Register(name, resp)
	}

	return operationJSON{Name: name, Done: true, Response: resp}
}

// putJSON marshals val and stores it under key in m.
func putJSON(m map[string]json.RawMessage, key string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}

	m[key] = raw

	return nil
}
