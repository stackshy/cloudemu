package iam

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// decodeJSONBody reads a required JSON request body into the struct v points
// to, writing a 400 and returning false on failure.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, ok := readBody(w, r)
	if !ok {
		return false
	}

	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"empty request body")
		return false
	}

	return parseBody(w, raw, v)
}

// decodeOptionalJSONBody is decodeJSONBody for a method whose body may be
// empty, which leaves v unchanged.
func decodeOptionalJSONBody(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, ok := readBody(w, r)
	if !ok {
		return false
	}

	return len(raw) == 0 || parseBody(w, raw, v)
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer func() { _ = r.Body.Close() }()

	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"could not read request body: "+err.Error())
		return nil, false
	}

	return raw, true
}

// parseBody decodes raw by the ProtoJSON field name rules: an unknown field is
// an error, and a field may use its lowerCamelCase or its original proto name.
// https://protobuf.dev/programming-guides/json/
func parseBody(w http.ResponseWriter, raw []byte, v any) bool {
	raw, msg := canonicalFields(raw, reflect.TypeOf(v).Elem(), "")
	if msg != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
		return false
	}

	if err := json.Unmarshal(raw, v); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"could not parse JSON body: "+err.Error())
		return false
	}

	return true
}

// canonicalFields renames the fields of the JSON object raw, and of the objects
// nested in it, to the json names of struct type t. path is the proto path of
// raw within the body. It returns the 400 message for a field t does not have,
// or that is set under both of its names. A raw that is not an object is
// returned as is, for json.Unmarshal to judge.
func canonicalFields(raw json.RawMessage, t reflect.Type, path string) (canonical json.RawMessage, msg string) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(raw, &in); err != nil || in == nil {
		return raw, ""
	}

	known := bodyFields(t)
	out := make(map[string]json.RawMessage, len(in))

	for _, key := range slices.Sorted(maps.Keys(in)) {
		field, ok := known[key]
		if !ok {
			return nil, unknownFieldMessage(key, path)
		}

		if _, twice := out[field.name]; twice {
			return nil, "Invalid JSON payload received. The field " + strconv.Quote(field.name) + " is set more than once."
		}

		value := in[key]

		if field.typ.Kind() == reflect.Struct {
			if value, msg = canonicalFields(value, field.typ, joinPath(path, protoName(field.name))); msg != "" {
				return nil, msg
			}
		}

		out[field.name] = value
	}

	canonical, err := json.Marshal(out)
	if err != nil {
		return raw, ""
	}

	return canonical, ""
}

func unknownFieldMessage(name, path string) string {
	at := ""
	if path != "" {
		at = " at '" + path + "'"
	}

	return "Invalid JSON payload received. Unknown name " + strconv.Quote(name) + at + ": Cannot find field."
}

// bodyField is one field of a request message.
type bodyField struct {
	name string // lowerCamelCase JSON name
	typ  reflect.Type
}

// bodyFields indexes the fields of struct type t by JSON name and proto name.
func bodyFields(t reflect.Type) map[string]bodyField {
	out := make(map[string]bodyField, t.NumField())

	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		field := bodyField{name: name, typ: t.Field(i).Type}
		out[name] = field
		out[protoName(name)] = field
	}

	return out
}

func joinPath(parent, name string) string {
	if parent == "" {
		return name
	}

	return parent + "." + name
}

// protoName converts a lowerCamelCase JSON name to the snake_case proto name.
func protoName(name string) string {
	var b strings.Builder

	for _, c := range name {
		if unicode.IsUpper(c) {
			b.WriteByte('_')
		}

		b.WriteRune(unicode.ToLower(c))
	}

	return b.String()
}
