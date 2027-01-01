package secretfilter

import (
	"regexp"
	"strings"
)

// lowerMap normalizes string values and makes each field available under both
// its lower-cased JSON name and its snake_case name.
func lowerMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))

	for k, v := range m {
		low := lowerValue(v)
		out[strings.ToLower(k)] = low
		out[snakeCase(k)] = low
	}

	return out
}

func lowerValue(v any) any {
	switch t := v.(type) {
	case string:
		return strings.ToLower(t)
	case map[string]any:
		return lowerMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = lowerValue(t[i])
		}

		return out
	}

	return v
}

func snakeCase(s string) string {
	upper := regexp.MustCompile(`[A-Z]`)

	return strings.ToLower(upper.ReplaceAllString(s, "_$0"))
}
