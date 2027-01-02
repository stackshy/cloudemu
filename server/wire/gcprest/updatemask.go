package gcprest

import "strings"

// MaskedField reports whether an update with the given updateMask overwrites
// the top-level field, named in its JSON form. Without a mask every field is
// overwritten. When the mask names only fields below it, sub lists them.
// Clients spell mask paths in JSON or in proto form (backup_window).
func MaskedField(updateMask, field string) (sub []string, ok bool) {
	named := false

	for _, path := range strings.Split(updateMask, ",") {
		path = JSONName(strings.TrimSpace(path))
		if path == "" {
			continue
		}

		if path == "*" || path == field {
			return nil, true
		}

		named = true

		if rest, below := strings.CutPrefix(path, field+"."); below {
			name, _, _ := strings.Cut(rest, ".")
			sub = append(sub, name)
		}
	}

	return sub, len(sub) > 0 || !named
}

// JSONName turns a proto field name or path into its JSON form: backup_window
// becomes backupWindow.
func JSONName(path string) string {
	head, rest, found := strings.Cut(path, "_")

	for found {
		var word string

		word, rest, found = strings.Cut(rest, "_")
		if word != "" {
			head += strings.ToUpper(word[:1]) + word[1:]
		}
	}

	return head
}
