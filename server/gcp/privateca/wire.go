package privateca

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
)

// maxBodyBytes caps a decoded request body.
const maxBodyBytes = 8 << 20

// outputKeys are the computed / output-only body keys CloudEmu injects itself from
// the stored resource's identity. They are stripped from an incoming request body
// so a caller cannot pin them, and re-injected on every read. Every other computed
// value (a CA's state / pemCaCertificates / tier, a certificate's pemCertificate /
// revocationDetails) is minted once into the stored resource by the provider and
// thereafter round-trips as a stable stored passthrough value.
//
//nolint:gochecknoglobals // immutable lookup set
var outputKeys = map[string]bool{
	"name": true, "createTime": true, "updateTime": true,
}

// operationJSON mirrors google.longrunning.Operation. Mutating LRO ops complete
// inline, so `done` is always true; `response` carries the resulting resource as
// an Any (create/patch/verbs and a certificateAuthorities delete), or
// google.protobuf.Empty for a caPools or certificateTemplates delete.
type operationJSON struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

// resourceName builds the full resource name for a collection, nesting under a
// caPool for the certificateAuthorities and certificates collections.
func resourceName(coll, project, location, caPool, id string) string {
	base := "projects/" + project + "/locations/" + location
	if caPool != "" {
		base += "/caPools/" + caPool
	}

	return base + "/" + coll + "/" + id
}

// decodeBody reads the request body once, normalizes integer enums to their
// canonical names, and returns the caller-supplied fields with the output-only
// keys stripped. The trailing segment of any body `name` is returned so a create
// can fall back to it when the id query param is absent.
func decodeBody(w http.ResponseWriter, r *http.Request) (fields map[string]json.RawMessage, bodyName string, ok bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "reading request body: "+err.Error()))
		return nil, "", false
	}

	all := map[string]json.RawMessage{}

	if len(raw) > 0 {
		if err := json.Unmarshal(normalizeEnumNumbers(raw), &all); err != nil {
			gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "malformed JSON body: "+err.Error()))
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

// toResourceJSON renders a driver resource as privateca/v1 wire JSON, merging the
// verbatim body fields with the computed name/createTime/updateTime output fields.
func (m meta) toResourceJSON(r *pcadriver.Resource) (json.RawMessage, error) {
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

	out := make(map[string]json.RawMessage, capHint)
	for k, v := range r.Fields {
		out[k] = v
	}

	if err := putJSON(out, "name", resourceName(m.coll, r.Project, r.Location, r.CaPool, r.ID)); err != nil {
		return nil, err
	}

	if err := putJSON(out, "createTime", formatTime(r.CreateTime)); err != nil {
		return nil, err
	}

	if err := putJSON(out, "updateTime", formatTime(r.UpdateTime)); err != nil {
		return nil, err
	}

	return json.Marshal(out)
}

// responseAny wraps a resource JSON object as a google.protobuf.Any (adding the
// "@type" discriminator), the shape a completed operation's `response` carries.
func (m meta) responseAny(resourceJSON json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(resourceJSON, &fields) != nil {
		return nil
	}

	fields["@type"] = json.RawMessage(`"` + m.typeURL + `"`)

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
