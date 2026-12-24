package secretmanager

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	opEq  = "="
	opNe  = "!="
	opLt  = "<"
	opLe  = "<="
	opGt  = ">"
	opGe  = ">="
	opHas = ":"

	wildcard = "*"
)

// comparison tests every value path reaches. A field the resource does not set
// reaches none, so only "!=" matches it.
func comparison(path []string, op, value string) predicate {
	return func(m map[string]any) bool {
		leaves := resolve(m, path)

		switch op {
		case opNe:
			return !slices.ContainsFunc(leaves, func(v any) bool { return equals(v, value) })
		case opEq:
			return slices.ContainsFunc(leaves, func(v any) bool { return equals(v, value) })
		case opHas:
			return slices.ContainsFunc(leaves, func(v any) bool { return has(v, value) })
		default:
			return slices.ContainsFunc(leaves, func(v any) bool { return ordered(v, op, value) })
		}
	}
}

// resolve walks path through item, fanning out over arrays.
func resolve(v any, path []string) []any {
	if arr, ok := v.([]any); ok {
		out := make([]any, 0, len(arr))
		for _, e := range arr {
			out = append(out, resolve(e, path)...)
		}

		return out
	}

	if len(path) == 0 {
		return []any{v}
	}

	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}

	next, ok := m[path[0]]
	if !ok {
		return nil
	}

	return resolve(next, path[1:])
}

func scalar(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(t), true
	}

	return "", false
}

// equals compares a leaf with the literal: times as instants, and a "*" in the
// literal as a wildcard.
func equals(v any, value string) bool {
	s, ok := scalar(v)
	if !ok {
		return false
	}

	if a, b, ok := times(s, value); ok {
		return a.Equal(b)
	}

	if !strings.Contains(value, wildcard) {
		return s == value
	}

	pattern := "^" + strings.ReplaceAll(regexp.QuoteMeta(value), `\*`, ".*") + "$"

	return regexp.MustCompile(pattern).MatchString(s)
}

// has implements ":": presence for "*", a key test on maps, a prefix test for a
// trailing "*" and otherwise a substring match. A resource name is also
// prefix-matched on its last segment.
func has(v any, value string) bool {
	if value == wildcard {
		return true
	}

	if m, ok := v.(map[string]any); ok {
		for k := range m {
			if has(k, value) {
				return true
			}
		}

		return false
	}

	s, ok := scalar(v)
	if !ok {
		return false
	}

	if prefix, ok := strings.CutSuffix(value, wildcard); ok {
		return strings.HasPrefix(s, prefix) || strings.HasPrefix(s[strings.LastIndexByte(s, '/')+1:], prefix)
	}

	return strings.Contains(s, value)
}

// times parses both sides as RFC 3339 instants or dates.
func times(a, b string) (at, bt time.Time, ok bool) {
	at, aok := parseInstant(a)
	bt, bok := parseInstant(b)

	return at, bt, aok && bok
}

func parseInstant(s string) (time.Time, bool) {
	s = strings.ToUpper(s)

	for _, layout := range []string{time.RFC3339Nano, time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}

	return time.Time{}, false
}

// compare orders a leaf against the literal as instants, then as numbers or
// durations ("3600s"), then as strings.
func compare(s, value string) int {
	if a, b, ok := times(s, value); ok {
		return a.Compare(b)
	}

	a, aErr := strconv.ParseFloat(strings.TrimSuffix(s, "s"), 64)
	b, bErr := strconv.ParseFloat(strings.TrimSuffix(value, "s"), 64)

	if aErr == nil && bErr == nil {
		return cmp.Compare(a, b)
	}

	return strings.Compare(s, value)
}

func ordered(v any, op, value string) bool {
	s, ok := scalar(v)
	if !ok {
		return false
	}

	c := compare(s, value)

	switch op {
	case opLt:
		return c < 0
	case opLe:
		return c <= 0
	case opGt:
		return c > 0
	default:
		return c >= 0
	}
}
