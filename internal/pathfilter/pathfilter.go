// Package pathfilter selects members of a JSON value by their dotted paths, as
// the source filters and the filter_path parameter of the OpenSearch REST API
// do.
package pathfilter

import (
	"slices"
	"strings"
)

// Source keeps the members of a JSON object whose dotted path matches an
// include pattern (all of them when there is none) and no exclude pattern. A
// "*" matches within or across path elements, as in a source filter. A pattern
// that names an object also matches a member written with a dotted key.
func Source(obj map[string]any, includes, excludes []string) map[string]any {
	return filter{match: sourceMatch}.apply(obj, includes, excludes)
}

// sourceMatch matches a path, or an object around it, against a pattern.
func sourceMatch(pattern, path string) bool {
	for i := range path {
		if path[i] == '.' && Glob(pattern, path[:i], false) {
			return true
		}
	}

	return Glob(pattern, path, false)
}

// Response applies the filter_path parameter: like Source, but "*"
// stays within one path element and "**" crosses them.
func Response(obj map[string]any, includes, excludes []string) map[string]any {
	return filter{match: responseMatch, dropEmptied: true}.apply(obj, includes, excludes)
}

// ResponseList is Response for a body that is an array: the paths start at its
// elements.
func ResponseList(list []any, includes, excludes []string) []any {
	out, _ := filter{match: responseMatch, dropEmptied: true}.value(list, "", includes, excludes).([]any)
	if out == nil {
		out = []any{}
	}

	return out
}

func responseMatch(pattern, path string) bool {
	return segmentsMatch(strings.Split(pattern, "."), strings.Split(path, "."))
}

// anySegments is the filter_path element that crosses path elements.
const anySegments = "**"

// segmentsMatch matches path elements against a pattern in which "**" stands
// for any number of them. As in Glob only the last "**" is ever retried,
// so the cost is at most len(pattern) * len(path).
func segmentsMatch(pattern, path []string) bool {
	pi, ti, star, mark := 0, 0, -1, 0

	for ti < len(path) {
		switch {
		case pi < len(pattern) && pattern[pi] == anySegments:
			star, mark = pi, ti
			pi++
		case pi < len(pattern) && Glob(pattern[pi], path[ti], false):
			pi++
			ti++
		case star >= 0:
			mark++
			pi, ti = star+1, mark
		default:
			return false
		}
	}

	for pi < len(pattern) && pattern[pi] == anySegments {
		pi++
	}

	return pi == len(pattern)
}

// filter filters a JSON value by dotted paths.
type filter struct {
	// match gives a wildcard its meaning.
	match func(pattern, path string) bool
	// dropEmptied leaves out an object or array of which nothing is left.
	dropEmptied bool
}

func (f filter) apply(obj map[string]any, includes, excludes []string) map[string]any {
	out, _ := f.value(obj, "", includes, excludes).(map[string]any)
	if out == nil {
		out = map[string]any{}
	}

	return out
}

// value returns nil when nothing under the value is selected.
func (f filter) value(v any, path string, includes, excludes []string) any {
	switch t := v.(type) {
	case map[string]any:
		return f.object(t, path, includes, excludes)
	case []any:
		out := make([]any, 0, len(t))

		for _, el := range t {
			if kept := f.value(el, path, includes, excludes); keeps(kept, el, includes) {
				out = append(out, kept)
			}
		}

		if len(out) == 0 && f.dropsEmpty(len(t), includes) {
			return nil
		}

		return out
	default:
		if len(includes) > 0 {
			return nil
		}

		return v
	}
}

func (f filter) object(obj map[string]any, path string, includes, excludes []string) any {
	out := map[string]any{}

	for k, member := range obj {
		sub := k
		if path != "" {
			sub = path + "." + k
		}

		if f.matches(sub, excludes) {
			continue
		}

		next := includes
		if f.matches(sub, includes) {
			next = nil // everything below is included
		}

		if kept := f.value(member, sub, next, excludes); keeps(kept, member, next) {
			out[k] = kept
		}
	}

	if len(out) == 0 && f.dropsEmpty(len(obj), includes) {
		return nil
	}

	return out
}

// keeps reports whether a filtered value stays: a null one does when it was
// null before and nothing narrows the selection.
func keeps(kept, was any, includes []string) bool {
	return kept != nil || (was == nil && len(includes) == 0)
}

// dropsEmpty reports whether an object or array that had size members and has
// none left goes away.
func (f filter) dropsEmpty(size int, includes []string) bool {
	return len(includes) > 0 || (f.dropEmptied && size > 0)
}

func (f filter) matches(path string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		return f.match(p, path)
	})
}

// Glob matches s against a pattern of "*" and, with single, "?"
// wildcards. "\" escapes the next character when single is set.
func Glob(pattern, s string, single bool) bool {
	p, t := []rune(pattern), []rune(s)
	pi, ti, star, mark := 0, 0, -1, 0

	for ti < len(t) {
		step, ok := globStep(p, pi, t[ti], single)

		switch {
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, ti
			pi++
		case ok:
			pi += step
			ti++
		case star >= 0:
			mark++
			pi, ti = star+1, mark
		default:
			return false
		}
	}

	for pi < len(p) && p[pi] == '*' {
		pi++
	}

	return pi == len(p)
}

// globStep matches one character against the pattern at pi and returns how far
// the pattern advances.
func globStep(p []rune, pi int, r rune, single bool) (step int, ok bool) {
	const escaped = 2

	switch {
	case pi >= len(p):
		return 0, false
	case single && p[pi] == '?':
		return 1, true
	case single && p[pi] == '\\' && pi+1 < len(p):
		return escaped, p[pi+1] == r
	default:
		return 1, p[pi] == r
	}
}
