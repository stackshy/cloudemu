package metastore

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	msdriver "github.com/stackshy/cloudemu/v2/services/metastore/driver"
)

// maxBodyBytes caps a decoded request body.
const maxBodyBytes = 8 << 20

// outputKeys are the computed / output-only body keys CloudEmu owns. They are
// stripped from an incoming request body so a caller cannot pin them. name,
// createTime, and updateTime are re-injected from the driver's computed identity
// on every read. uid, endpointUri, artifactGcsUri, state, and stateMessage are
// also output-only, but rather than being re-derived on every read they are
// seeded once at create (see seedService) and thereafter round-trip as stable
// stored passthrough values, so the create response and every later GET report
// identical values (the classic Dataproc Metastore drift point).
//
//nolint:gochecknoglobals // immutable lookup set
var outputKeys = map[string]bool{
	"name": true, "createTime": true, "updateTime": true,
	"uid": true, "endpointUri": true, "artifactGcsUri": true,
	"state": true, "stateMessage": true, "metadataManagementActivity": true,
}

// operationJSON mirrors google.longrunning.Operation. Mutating ops complete
// inline, so `done` is always true; `response` carries the resulting service
// (an Any for create/patch, google.protobuf.Empty for delete).
type operationJSON struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

// decodeBody reads the request body once, normalizes integer enums to their
// canonical names, and returns the caller-supplied fields with the output-only
// keys stripped. The trailing segment of any body `name` is returned so a create
// can fall back to it when the serviceId query param is absent.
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
		if outputKeys[k] {
			continue
		}

		out[k] = v
	}

	return out, bodyName, true
}

// toResourceJSON renders a driver service as metastore/v1 wire JSON, merging the
// verbatim body fields (including the seeded output-only and defaulted values)
// with the computed name/createTime/updateTime output fields.
func toResourceJSON(r *msdriver.Resource) (json.RawMessage, error) {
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

	if err := putJSON(m, "createTime", formatTime(r.CreateTime)); err != nil {
		return nil, err
	}

	if err := putJSON(m, "updateTime", formatTime(r.UpdateTime)); err != nil {
		return nil, err
	}

	return json.Marshal(m)
}

// responseAny wraps a service JSON object as a google.protobuf.Any (adding the
// "@type" discriminator), the shape a completed operation's `response` carries.
func responseAny(resourceJSON json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(resourceJSON, &fields) != nil {
		return nil
	}

	fields["@type"] = json.RawMessage(`"` + serviceTypeURL + `"`)

	out, err := json.Marshal(fields)
	if err != nil {
		return nil
	}

	return out
}

// writeService renders a driver service as metastore/v1 wire JSON.
func writeService(w http.ResponseWriter, res *msdriver.Resource) {
	raw, err := toResourceJSON(res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// writeResourceOperation writes a completed operation carrying the service as its
// Any-typed response (create/patch).
func (h *Handler) writeResourceOperation(w http.ResponseWriter, op *msdriver.Operation, res *msdriver.Resource) {
	raw, err := toResourceJSON(res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.doneOperation(op, responseAny(raw)))
}

// doneOperation builds a completed google.longrunning.Operation and records it
// with the shared LRO poller (a no-op on a nil registry) so a client polling the
// returned name resolves the same done operation (with its response
// and metadata).
func (h *Handler) doneOperation(op *msdriver.Operation, resp json.RawMessage) operationJSON {
	meta := operationMetadata(op)

	if h.ops != nil {
		h.ops.RegisterWithMetadata(op.Name, resp, meta)
	}

	return operationJSON{Name: op.Name, Done: true, Metadata: meta, Response: resp}
}

// opMetaTypeURL is the Any type URL of the service's OperationMetadata.
const opMetaTypeURL = "type.googleapis.com/google.cloud.metastore.v1.OperationMetadata"

// operationMetadata returns op's OperationMetadata as an Any, or nil for an
// operation this server did not create.
func operationMetadata(op *msdriver.Operation) json.RawMessage {
	return opmeta.Metadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type)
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

// formatTime renders t as RFC3339Nano; a zero time renders as the empty string.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339Nano)
}
