package scheduler

import (
	"encoding/json"
	"fmt"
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

// validMethods is the set of accepted HttpMethod names, for request validation.
//
//nolint:gochecknoglobals // immutable lookup set
var validMethods = map[string]bool{
	methodUnspecified: true, methodPost: true, methodGet: true, methodHead: true, methodPut: true,
	methodDelete: true, methodPatch: true, methodOptions: true,
}

// enumValueError is a number that is no value of its enum field. The text is the
// one Google's JSON parser returns.
type enumValueError struct {
	path     string
	enumType string
	value    float64
}

func (e *enumValueError) Error() string {
	return fmt.Sprintf("Invalid value at '%s' (%s), %v", e.path, e.enumType, e.value)
}

// normalizeEnumNumbers rewrites integer enum values (httpMethod, state) to their
// canonical names before the body is decoded, so a GAPIC client that marshals
// enums as protojson integers and a string client (Terraform's google provider,
// gcloud) that sends the names both land on the same stored value. Only fields
// whose names uniquely identify a Cloud Scheduler enum are rewritten, and only
// when their value is a JSON number, so genuine numeric fields are left intact.
// A number the enum does not have, a fraction included, is an error.
func normalizeEnumNumbers(raw []byte) ([]byte, error) {
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	if err := walkEnums(root, "job"); err != nil {
		return nil, err
	}

	return json.Marshal(root)
}

// walkEnums recursively rewrites the integer enum values below path to their
// canonical names.
func walkEnums(v any, path string) error {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			fieldPath := path + "." + k

			n, isNumber := val.(float64)
			if !isNumber {
				if err := walkEnums(val, fieldPath); err != nil {
					return err
				}

				continue
			}

			enumType, names := enumOf(k)
			if names == nil {
				continue
			}

			name, ok := byNumber(names, n)
			if !ok {
				return &enumValueError{path: fieldPath, enumType: enumType, value: n}
			}

			t[k] = name
		}
	case []any:
		for _, e := range t {
			if err := walkEnums(e, path); err != nil {
				return err
			}
		}
	}

	return nil
}

// enumOf returns the type name and ordinal name table of a Cloud Scheduler enum
// field, or a nil table when the field is not one.
func enumOf(field string) (enumType string, names []string) {
	switch field {
	case "httpMethod":
		return "HttpMethod", httpMethodNames
	case "state":
		return "State", stateNames
	default:
		return "", nil
	}
}

// byNumber resolves a JSON number against an ordinal name table. It returns
// ok=false for a fraction or a number outside the table.
func byNumber(names []string, n float64) (string, bool) {
	for i, name := range names {
		if float64(i) == n {
			return name, true
		}
	}

	return "", false
}
