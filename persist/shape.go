package persist

import (
	"encoding/json"
	"slices"
	"strings"
)

// Shape describes a service state by its JSON types and element counts, and
// ignores every name and leaf value. Two freshly built providers have equal
// shapes although their ids and times differ, and a resource a user made
// always adds elements. A changed value in a default resource, such as a tag
// value of the default VPC, does not show.
func Shape(state json.RawMessage) string {
	var v any
	if err := json.Unmarshal(state, &v); err != nil {
		return "invalid"
	}

	return shapeOf(v)
}

func shapeOf(v any) string {
	switch v := v.(type) {
	case map[string]any:
		parts := make([]string, 0, len(v))
		for _, e := range v {
			parts = append(parts, shapeOf(e))
		}

		return "{" + joinSorted(parts) + "}"
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = shapeOf(e)
		}

		return "[" + joinSorted(parts) + "]"
	case string:
		return "s"
	case float64:
		return "n"
	case bool:
		return "b"
	default:
		return "0"
	}
}

// joinSorted joins parts in sorted order: a map has no order, and a list built
// from one has none either.
func joinSorted(parts []string) string {
	slices.Sort(parts)

	return strings.Join(parts, "")
}
