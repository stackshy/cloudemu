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
// "*" matches within or across path elements, as in a source filter.
func Source(obj map[string]any, includes, excludes []string) map[string]any {
	return matcher(func(pattern, path string) bool { return Glob(pattern, path, false) }).apply(obj, includes, excludes)
}

// Response applies the filter_path parameter: like Source, but "*"
// stays within one path element and "**" crosses them.
func Response(obj map[string]any, includes, excludes []string) map[string]any {
	return matcher(func(pattern, path string) bool {
		return segmentsMatch(strings.Split(pattern, "."), strings.Split(path, "."))
	}).apply(obj, includes, excludes)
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

// matcher filters a JSON value by dotted paths with its own meaning of a
// wildcard.
type matcher func(pattern, path string) bool

func (f matcher) apply(obj map[string]any, includes, excludes []string) map[string]any {
	out, _ := f.value(obj, "", includes, excludes).(map[string]any)
	if out == nil {
		out = map[string]any{}
	}

	return out
}

// value returns nil when nothing under the value is selected.
func (f matcher) value(v any, path string, includes, excludes []string) any {
	switch t := v.(type) {
	case map[string]any:
		return f.object(t, path, includes, excludes)
	case []any:
		out := make([]any, 0, len(t))

		for _, el := range t {
			if kept := f.value(el, path, includes, excludes); kept != nil || (el == nil && len(includes) == 0) {
				out = append(out, kept)
			}
		}

		if len(out) == 0 && len(includes) > 0 {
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

func (f matcher) object(obj map[string]any, path string, includes, excludes []string) any {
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

		if kept := f.value(member, sub, next, excludes); kept != nil || (member == nil && len(next) == 0) {
			out[k] = kept
		}
	}

	if len(out) == 0 && len(includes) > 0 {
		return nil
	}

	return out
}

func (f matcher) matches(path string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		return f(strings.TrimSuffix(p, ".*"), path) || f(p, path)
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
