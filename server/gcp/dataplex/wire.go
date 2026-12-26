package dataplex

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpenum"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dpdriver "github.com/stackshy/cloudemu/v2/services/dataplex/driver"
)

// maxBodyBytes caps a decoded request body.
const maxBodyBytes = 8 << 20

// outputKeys are the computed / output-only body keys CloudEmu populates itself.
// They are stripped from an incoming request body so a caller cannot pin them,
// and re-injected deterministically on every read (see computed.go), keeping a
// Terraform refresh drift-free. Every other body key is carried verbatim.
//
//nolint:gochecknoglobals // immutable lookup set
var outputKeys = map[string]bool{
	"name": true, "uid": true, "state": true, "createTime": true, "updateTime": true,
	"serviceAccount":  true,
	"assetStatus":     true,
	"metastoreStatus": true,
	"resourceStatus":  true,
	"securityStatus":  true,
	"discoveryStatus": true,
}

// operationJSON mirrors google.longrunning.Operation. Mutating ops complete
// inline, so `done` is always true; `response` carries the resulting resource (an
// Any for create/patch, google.protobuf.Empty for delete).
type operationJSON struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

// decodeBody reads the request body once, rewrites numeric enums to their
// value names, and returns the caller-supplied fields
// with the output-only keys stripped. The trailing segment of any body `name` is
// returned so a create can fall back to it when the id query param is absent.
func decodeBody(
	w http.ResponseWriter, r *http.Request, enums gcpenum.Fields,
) (fields map[string]json.RawMessage, bodyName string, ok bool) {
	in, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "reading request body: "+err.Error())
		return nil, "", false
	}

	// The gapic REST client sends enums as numbers; store the value names.
	raw, err := gcpenum.Normalize(in, enums)
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return nil, "", false
	}

	all := map[string]json.RawMessage{}

	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &all); err != nil {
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

// resourceName rebuilds a resource's full GCP name from its stored components,
// mirroring the driver's stable names.
func resourceName(r *dpdriver.Resource) string {
	scope := "projects/" + r.Project + "/locations/" + r.Location

	switch {
	case r.Lake == "":
		return scope + "/lakes/" + r.ID
	case r.Zone == "":
		return scope + "/lakes/" + r.Lake + "/zones/" + r.ID
	default:
		return scope + "/lakes/" + r.Lake + "/zones/" + r.Zone + "/assets/" + r.ID
	}
}

// renderResource renders a driver resource as dataplex/v1 wire JSON, merging the
// verbatim body fields with the computed name/createTime/updateTime identity
// fields and the level's output-only fields (uid, state, status blocks, a lake's
// service_account). Everything is derived from stable stored inputs, so every
// read is byte-identical and a Terraform refresh never drifts.
func renderResource(rt *route, lvl *level, r *dpdriver.Resource) (json.RawMessage, error) {
	m := make(map[string]json.RawMessage, len(r.Fields)+minComputedFields)
	for k, v := range r.Fields {
		m[k] = storedEnumNames(lvl.enums, k, v)
	}

	if err := putJSON(m, "name", resourceName(r)); err != nil {
		return nil, err
	}

	if err := putJSON(m, "createTime", formatTime(r.CreateTime)); err != nil {
		return nil, err
	}

	if err := putJSON(m, "updateTime", formatTime(r.UpdateTime)); err != nil {
		return nil, err
	}

	if lvl.injectComputed != nil {
		lvl.injectComputed(rt, r, m)
	}

	return json.Marshal(m)
}

// storedEnumNames renders the stored top-level field k with any numeric enum
// in it as its value name. Fields stored before request bodies were normalized
// can hold numbers; only the response changes, never the stored bytes.
func storedEnumNames(enums gcpenum.Fields, k string, v json.RawMessage) json.RawMessage {
	if e, ok := enums[k]; ok {
		if name, known := gcpenum.Name(v, e); known {
			if out, err := json.Marshal(name); err == nil {
				return out
			}
		}

		return v
	}

	if sub := gcpenum.Sub(enums, k); sub != nil {
		return gcpenum.NormalizeStored(v, sub)
	}

	return v
}

// writeResource renders a driver resource and writes it as the HTTP response
// (get).
func writeResource(w http.ResponseWriter, rt *route, lvl *level, res *dpdriver.Resource) {
	raw, err := renderResource(rt, lvl, res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// writeResourceOperation writes a completed operation carrying the resource as its
// Any-typed response (create/patch).
func (h *Handler) writeResourceOperation(w http.ResponseWriter, rt *route, lvl *level, op *dpdriver.Operation, res *dpdriver.Resource) {
	raw, err := renderResource(rt, lvl, res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.doneOperation(op, responseAny(raw, lvl.typeURL)))
}

// doneOperation builds a completed google.longrunning.Operation and records it
// with the shared LRO poller (a no-op on a nil registry) so a client polling the
// returned name resolves the same done operation (with its response
// and metadata).
func (h *Handler) doneOperation(op *dpdriver.Operation, resp json.RawMessage) operationJSON {
	meta := operationMetadata(op)

	if h.ops != nil {
		h.ops.RegisterWithMetadata(op.Name, resp, meta)
	}

	return operationJSON{Name: op.Name, Done: true, Metadata: meta, Response: resp}
}

// opMetaTypeURL is the Any type URL of the service's OperationMetadata.
const opMetaTypeURL = "type.googleapis.com/google.cloud.dataplex.v1.OperationMetadata"

// operationMetadata returns op's OperationMetadata as an Any, or nil for an
// operation this server did not create.
func operationMetadata(op *dpdriver.Operation) json.RawMessage {
	return opmeta.Metadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type)
}

// emptyResponse is google.protobuf.Empty wrapped as an Any, a delete
// operation's response. The gapic Delete*Operation Wait rejects a done
// operation without one ("unsupported result type <nil>").
//
//nolint:gochecknoglobals // immutable wire constant
var emptyResponse = json.RawMessage(`{"@type":"type.googleapis.com/google.protobuf.Empty"}`)

// responseAny wraps a resource JSON object as a google.protobuf.Any (adding the
// "@type" discriminator), the shape a completed operation's `response` carries. A
// wrong or missing typeUrl makes a Terraform LRO wait hang, so the exact proto
// type name matters.
func responseAny(resourceJSON json.RawMessage, typeURL string) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(resourceJSON, &fields) != nil {
		return nil
	}

	fields["@type"] = json.RawMessage(`"` + typeURL + `"`)

	out, err := json.Marshal(fields)
	if err != nil {
		return nil
	}

	return out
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
