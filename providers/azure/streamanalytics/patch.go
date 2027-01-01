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
// depth. A patch that is not an object is an InvalidArgument error.
func mergeProperties(stored, patch json.RawMessage) (json.RawMessage, error) {
	over, ok := decodeObject(patch)
	if !ok {
		return nil, cerrors.New(cerrors.InvalidArgument, "properties must be a JSON object")
	}

	merged, ok := decodeObject(stored)
	if !ok {
		merged = map[string]any{}
	}

	mergeObject(merged, over)

	return json.Marshal(merged)
}

// mergeObject lays patch over dst. An object merges and any other value, a list
// included, replaces the stored one. A null changes nothing: Azure keeps the
// stored property then.
//
// The stored settings of a type say nothing about another type, so an object
// that changes its type starts with new ones: a Json serialization that becomes
// Avro does not keep its encoding.
func mergeObject(dst, patch map[string]any) {
	if changesType(dst, patch) {
		delete(dst, propertiesField)
	}

	for k, v := range patch {
		switch v := v.(type) {
		case nil:
		case map[string]any:
			child, ok := dst[k].(map[string]any)
			if !ok {
				child = map[string]any{}
				dst[k] = child
			}

			mergeObject(child, v)
		default:
			dst[k] = v
		}
	}
}

// changesType reports whether patch names another type than dst has.
func changesType(dst, patch map[string]any) bool {
	from, _ := dst[typeField].(string)
	to, _ := patch[typeField].(string)

	return from != "" && to != "" && !strings.EqualFold(from, to)
}

// decodeObject decodes raw when it is one JSON object and nothing else. A number
// keeps every digit.
func decodeObject(raw json.RawMessage) (map[string]any, bool) {
	if !json.Valid(raw) { // Decode would stop after the first value
		return nil, false
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var obj map[string]any
	if dec.Decode(&obj) != nil {
		return nil, false
	}

	return obj, obj != nil
}

// isNull reports whether raw is the JSON null.
func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
