package expr

import (
	"encoding/base64"
	"strings"
)

// The single keys of the self-describing JSON objects TagItem writes for the
// values whose type plain JSON loses, next to NumberJSONTag. mapJSONTag wraps an
// ordinary map whose only key could be taken for a tag.
const (
	jsonTagPrefix    = "$ddb"
	mapJSONTag       = "$ddbM"
	binaryJSONTag    = "$ddbB"
	stringSetJSONTag = "$ddbSS"
	numberSetJSONTag = "$ddbNS"
	binarySetJSONTag = "$ddbBS"
)

// TagItem returns a copy of item for a snapshot, in which every Binary (B) and
// set (SS/NS/BS) attribute, also one in a nested map or list, is wrapped in a
// self-describing object such as {"$ddbB":"aGVsbG8="}. Plain JSON would make a
// string of the one and a list of the other. RetypeItem is its inverse.
func TagItem(item map[string]any) map[string]any {
	return mapItem(item, tagValue)
}

func tagValue(v any) any {
	switch t := v.(type) {
	case []byte:
		return map[string]any{binaryJSONTag: tagBinary(t)}
	case StringSet:
		return map[string]any{stringSetJSONTag: t}
	case NumberSet:
		return map[string]any{numberSetJSONTag: t}
	case BinarySet:
		out := make([]string, len(t))
		for i := range t {
			out[i] = tagBinary(t[i])
		}

		return map[string]any{binarySetJSONTag: out}
	case map[string]any:
		if looksTagged(t) {
			return map[string]any{mapJSONTag: TagItem(t)}
		}

		return TagItem(t)
	case []any:
		return mapList(t, tagValue)
	default:
		return v
	}
}

// tagBinary encodes b as encoding/json does, but a nil b as the empty string
// instead of null.
func tagBinary(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func looksTagged(m map[string]any) bool {
	for k := range m {
		return len(m) == 1 && strings.HasPrefix(k, jsonTagPrefix)
	}

	return false
}

// RetypeItem walks a decoded item and reconstructs every DynamoDB Number (N),
// Binary (B) and set (SS/NS/BS) attribute that a generic map[string]any JSON
// round-trip left as a self-describing object such as {"$ddbN":"25"},
// recursing through nested maps and lists. A bare JSON number decodes into any
// as float64, which would silently drop exact-decimal precision; the tag form
// survives the round-trip and this rebuilds it. Both the persist snapshot path
// and per-driver snapshots use it so item values restore losslessly. A nil item
// stays nil.
func RetypeItem(item map[string]any) map[string]any {
	return mapItem(item, RetypeValue)
}

// RetypeValue reconstructs a single decoded value, recursing through maps and
// lists. A one-key map carrying a tag becomes the value it describes;
// everything else is returned structurally unchanged.
func RetypeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		if typed, ok := retypeTagged(t); ok {
			return typed
		}

		return RetypeItem(t)
	case []any:
		return mapList(t, RetypeValue)
	default:
		return v
	}
}

// retypeTagged rebuilds the value a self-describing object stands for. Any
// other map reports false.
func retypeTagged(m map[string]any) (any, bool) {
	if len(m) != 1 {
		return nil, false
	}

	for tag, v := range m {
		switch tag {
		case NumberJSONTag:
			s, ok := v.(string)
			return Number(s), ok
		case binaryJSONTag:
			return retypeBinary(v)
		case stringSetJSONTag:
			set, ok := retypeSet(v, func(e any) (string, bool) { s, ok := e.(string); return s, ok })
			return StringSet(set), ok
		case numberSetJSONTag:
			set, ok := retypeSet(v, retypeNumber)
			return NumberSet(set), ok
		case binarySetJSONTag:
			set, ok := retypeSet(v, retypeBinary)
			return BinarySet(set), ok
		case mapJSONTag:
			inner, ok := v.(map[string]any)
			return RetypeItem(inner), ok
		}
	}

	return nil, false
}

// retypeNumber rebuilds an element of a number set. It looks no deeper than the
// element, so nested maps that look like sets are not walked twice per level.
func retypeNumber(v any) (Number, bool) {
	m, _ := v.(map[string]any)
	s, ok := m[NumberJSONTag].(string)

	return Number(s), ok && len(m) == 1
}

func retypeBinary(v any) ([]byte, bool) {
	s, ok := v.(string)
	if !ok {
		return nil, false
	}

	b, err := base64.StdEncoding.DecodeString(s)

	return b, err == nil
}

// retypeSet rebuilds the elements of a set. It reports false when one of them
// is not of the set's type.
func retypeSet[E any](v any, retype func(any) (E, bool)) ([]E, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, false
	}

	out := make([]E, len(list))

	for i := range list {
		if out[i], ok = retype(list[i]); !ok {
			return nil, false
		}
	}

	return out, true
}

func mapItem(item map[string]any, convert func(any) any) map[string]any {
	if item == nil {
		return nil
	}

	out := make(map[string]any, len(item))
	for k, v := range item {
		out[k] = convert(v)
	}

	return out
}

func mapList(list []any, convert func(any) any) []any {
	out := make([]any, len(list))
	for i := range list {
		out[i] = convert(list[i])
	}

	return out
}
