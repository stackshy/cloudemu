package iam

import (
	"errors"
	"fmt"
	"strings"
)

var errInvalidMaskPath = errors.New("invalid update mask path")

// maskSet is a parsed updateMask. all is true when the mask is empty or "*",
// meaning every mutable field is replaced.
type maskSet struct {
	all   bool
	paths map[string]bool
}

// has reports whether the named (camelCase) field is covered by the mask.
func (m maskSet) has(field string) bool {
	return m.all || m.paths[field]
}

// parseUpdateMask parses a comma-separated FieldMask against the allowed
// camelCase field names. snake_case spellings are accepted and normalised.
// An unknown path is an error so the caller can answer 400 INVALID_ARGUMENT.
func parseUpdateMask(raw string, allowed ...string) (maskSet, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return maskSet{all: true}, nil
	}

	ok := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		ok[a] = true
	}

	out := maskSet{paths: map[string]bool{}}

	for _, p := range strings.Split(raw, ",") {
		p = camelCase(strings.TrimSpace(p))
		if !ok[p] {
			return maskSet{}, fmt.Errorf("%w %q; supported paths: %s", errInvalidMaskPath, p, strings.Join(allowed, ", "))
		}

		out.paths[p] = true
	}

	return out, nil
}

// camelCase converts snake_case to lowerCamelCase.
func camelCase(s string) string {
	if !strings.Contains(s, "_") {
		return s
	}

	parts := strings.Split(s, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}

	return strings.Join(parts, "")
}
