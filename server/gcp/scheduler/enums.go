package scheduler

import (
	"encoding/json"
	"strconv"
)

// HttpMethod enum names (google.cloud.scheduler.v1.HttpMethod). POST is the
// documented default for HTTP_METHOD_UNSPECIFIED.
const (
	methodUnspecified = "HTTP_METHOD_UNSPECIFIED"

	methodPost    = "POST"
	methodGet     = "GET"
	methodHead    = "HEAD"
	methodPut     = "PUT"
	methodDelete  = "DELETE"
	methodPatch   = "PATCH"
	methodOptions = "OPTIONS"
)

// httpMethodNames maps the HttpMethod proto integer value to its canonical name.
//
//nolint:gochecknoglobals // immutable ordinal enum table
var httpMethodNames = []string{
	methodUnspecified, methodPost, methodGet, methodHead, methodPut, methodDelete, methodPatch, methodOptions,
}

// stateNames maps the State proto integer value to its canonical name.
//
//nolint:gochecknoglobals // immutable ordinal enum table
var stateNames = []string{"STATE_UNSPECIFIED", "ENABLED", "PAUSED", "DISABLED", "UPDATE_FAILED"}

// normalizeEnumNumbers rewrites integer enum values (httpMethod, state) to their
// canonical names before the body is decoded, so a GAPIC client that marshals
// enums as protojson integers and a string client (Terraform's google provider,
// gcloud) that sends the names both land on the same stored value. Only fields
// whose names uniquely identify a Cloud Scheduler enum are rewritten, and only
// when their value is a JSON number, so genuine numeric fields are left intact.
// A number the enum does not have, a fraction included, becomes its own text,
// which the backend refuses like any other unknown name.
func normalizeEnumNumbers(raw []byte) []byte {
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return raw // let the strict decode surface the parse error
	}

	walkEnums(root)

	out, err := json.Marshal(root)
	if err != nil {
		return raw
	}

	return out
}

// walkEnums recursively rewrites integer enum values to their canonical names.
func walkEnums(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if n, ok := val.(float64); ok {
				if name, ok := enumName(k, n); ok {
					t[k] = name
				}

				continue
			}

			walkEnums(val)
		}
	case []any:
		for _, e := range t {
			walkEnums(e)
		}
	}
}

// enumName maps a (field, number) pair to the canonical enum name, returning
// ok=false when the field is not a known Cloud Scheduler enum.
func enumName(field string, n float64) (string, bool) {
	switch field {
	case "httpMethod":
		return nameOf(httpMethodNames, n), true
	case "state":
		return nameOf(stateNames, n), true
	default:
		return "", false
	}
}

// nameOf resolves an enum number against its ordinal name table. A number the
// table does not have is returned as text.
func nameOf(names []string, n float64) string {
	for i, name := range names {
		if float64(i) == n {
			return name
		}
	}

	return strconv.FormatFloat(n, 'f', -1, 64)
}
