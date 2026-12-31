package accesscontextmanager

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	acmdriver "github.com/stackshy/cloudemu/v2/services/accesscontextmanager/driver"
)

// maxBodyBytes caps a decoded request body.
const maxBodyBytes = 8 << 20

// outputKeys are the computed / output-only body keys CloudEmu populates itself.
// They are stripped from an incoming request body so a caller cannot pin them,
// and re-injected from the stored resource on every read.
//
//nolint:gochecknoglobals // immutable lookup set
var outputKeys = map[string]bool{
	"name": true, "etag": true, "createTime": true, "updateTime": true,
}

// operationJSON mirrors google.longrunning.Operation. Mutating ops complete
// inline, so `done` is always true; `response` carries the resulting resource
// as an Any (create/patch, google.protobuf.Empty for delete).
type operationJSON struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Response json.RawMessage `json:"response,omitempty"`
}

// decodeBody reads the request body once and returns the caller-supplied fields
// with the output-only keys stripped. The trailing segment of any body `name`
// is returned so a create can fall back to it when the id query param is absent.
func decodeBody(w http.ResponseWriter, r *http.Request) (fields map[string]json.RawMessage, bodyName string, ok bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "reading request body: "+err.Error()))
		return nil, "", false
	}

	all := map[string]json.RawMessage{}

	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &all); err != nil {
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

// policyToJSON renders a policy as accesscontextmanager/v1 wire JSON, merging the
// verbatim body fields with the computed name/etag/createTime/updateTime.
func policyToJSON(p *acmdriver.Policy) (json.RawMessage, error) {
	m := make(map[string]json.RawMessage, len(p.Fields)+minComputedFields)
	for k, v := range p.Fields {
		m[k] = v
	}

	if err := putJSON(m, "name", "accessPolicies/"+p.Number); err != nil {
		return nil, err
	}

	if err := putJSON(m, "etag", p.Etag); err != nil {
		return nil, err
	}

	if err := putJSON(m, "createTime", formatTime(p.CreateTime)); err != nil {
		return nil, err
	}

	if err := putJSON(m, "updateTime", formatTime(p.UpdateTime)); err != nil {
		return nil, err
	}

	return json.Marshal(m)
}

// toChildJSON renders a level or perimeter as accesscontextmanager/v1 wire JSON,
// merging the verbatim body fields with the computed name and etag, plus the
// create/update timestamps for a collection that surfaces them (perimeters).
func (c *childColl) toChildJSON(ch *acmdriver.Child) (json.RawMessage, error) {
	m := make(map[string]json.RawMessage, len(ch.Fields)+minComputedFields)
	for k, v := range ch.Fields {
		m[k] = v
	}

	if err := putJSON(m, "name", childResourceName(c.seg, ch.PolicyNumber, ch.ID)); err != nil {
		return nil, err
	}

	if err := putJSON(m, "etag", ch.Etag); err != nil {
		return nil, err
	}

	if c.emitTS {
		if err := putJSON(m, "createTime", formatTime(ch.CreateTime)); err != nil {
			return nil, err
		}

		if err := putJSON(m, "updateTime", formatTime(ch.UpdateTime)); err != nil {
			return nil, err
		}
	}

	return json.Marshal(m)
}

// responseAny wraps a resource JSON object as a google.protobuf.Any (adding the
// "@type" discriminator), the shape a completed operation's `response` carries.
func responseAny(typeURL string, resourceJSON json.RawMessage) json.RawMessage {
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
