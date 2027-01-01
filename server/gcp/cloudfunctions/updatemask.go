package cloudfunctions

import (
	"net/url"
	"strings"
	"unicode"
)

// parseUpdateMask reads the "updateMask" query parameter, a comma-separated
// list of field paths. It returns nil when there is none.
func parseUpdateMask(q url.Values) []string {
	var paths []string

	for _, p := range strings.Split(q.Get("updateMask"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, lowerCamel(p))
		}
	}

	return paths
}

// lowerCamel converts a field mask path to the JSON field names. A FieldMask
// may name fields in either form, and gcloud sends service_config.available_memory.
func lowerCamel(path string) string {
	var b strings.Builder

	upper := false

	for _, r := range path {
		switch {
		case r == '_':
			upper = true
		case upper:
			b.WriteRune(unicode.ToUpper(r))

			upper = false
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}
