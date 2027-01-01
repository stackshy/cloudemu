package streamanalytics

import (
	"bytes"
	"encoding/json"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	// typeField names the kind of a datasource, a serialization, a binding or a
	// function.
	typeField = "type"
	// propertiesField holds the settings that belong to the type beside it.
	propertiesField = "properties"
)

// mergeProperties returns stored with the fields of patch laid over it at every
// depth. An object merges, null removes a field and any other value, a list
// included, replaces the stored one. A patch that is not an object is an
// InvalidArgument error.
func mergeProperties(stored, patch json.RawMessage) (json.RawMessage, error) {
	over, ok := jsonObject(patch)
	if !ok {
		return nil, cerrors.New(cerrors.InvalidArgument, "properties must be a JSON object")
	}

	base, _ := jsonObject(stored)

	return mergeObjects(base, over)
}

// mergeObjects lays over on base. The stored settings of a type say nothing
// about another type, so an object that changes its type starts with new ones:
// a Json serialization that becomes Avro does not keep its encoding.
func mergeObjects(base, over map[string]json.RawMessage) (json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}

	if changesType(base, over) {
		delete(out, propertiesField)
	}

	for k, v := range over {
		if isNull(v) {
			delete(out, k)
			continue
		}

		child, ok := jsonObject(v)
		if !ok {
			out[k] = v
			continue
		}

		// Merging into nothing still drops the nulls of the patch.
		stored, _ := jsonObject(out[k])

		merged, err := mergeObjects(stored, child)
		if err != nil {
			return nil, err
		}

		out[k] = merged
	}

	return json.Marshal(out)
}

// changesType reports whether over names another type than base has.
func changesType(base, over map[string]json.RawMessage) bool {
	from, to := jsonString(base[typeField]), jsonString(over[typeField])

	return from != "" && to != "" && !strings.EqualFold(from, to)
}

// jsonObject decodes raw when it is a JSON object. The values stay raw, so a
// number keeps every digit.
func jsonObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &obj) != nil {
		return nil, false
	}

	return obj, obj != nil
}

// jsonString decodes raw when it is a JSON string, and returns "" otherwise.
func jsonString(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return ""
	}

	return s
}

// isNull reports whether raw is the JSON null.
func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
