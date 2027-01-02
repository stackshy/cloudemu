package gcpfilter

import (
	"cmp"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// AIPFilter is a filter in the dialect the Google admin APIs such as Spanner
// document: the grammar above plus NOT, with field names and values compared
// without regard to case and create_time matching createTime. A nil *AIPFilter
// matches everything.
type AIPFilter struct {
	filter *Filter
}

// CompileAIP parses expr and rejects a comparison on a field whose first
// segment is not in fields. Without fields every name is taken, and one the
// item does not have matches nothing.
func CompileAIP(expr string, fields ...string) (*AIPFilter, error) {
	f, err := compile(expr, true)
	if err != nil || f == nil {
		return nil, err
	}

	allowed := make(map[string]bool, len(fields))
	for _, name := range fields {
		allowed[foldField(name)] = true
	}

	if len(fields) > 0 && !onlyFields(f.root, allowed) {
		return nil, ErrInvalid
	}

	return &AIPFilter{filter: f}, nil
}

// Match reports whether item (any JSON-marshalable wire struct) satisfies f.
func (f *AIPFilter) Match(item any) bool {
	if f == nil {
		return true
	}

	raw, err := json.Marshal(item)
	if err != nil {
		return false
	}

	var m any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}

	folded, ok := fold(m).(map[string]any)

	return ok && f.filter.root.eval(folded)
}

func foldField(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, "_", ""))
}

// isLabelMap reports whether the folded field holds keys a user chose, which
// keep their underscores.
func isLabelMap(field string) bool {
	return field == "labels" || field == "userlabels"
}

// foldPath folds the field names of a dotted path and lowercases the label key
// after them.
func foldPath(path string) string {
	parts := strings.Split(path, ".")
	userKey := false

	for i, part := range parts {
		if userKey {
			parts[i] = strings.ToLower(part)
			continue
		}

		parts[i] = foldField(part)
		userKey = isLabelMap(parts[i])
	}

	return strings.Join(parts, ".")
}

// fold lowercases every string value and folds every object key.
func fold(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			field := foldField(k)
			if labels, ok := e.(map[string]any); ok && isLabelMap(field) {
				out[field] = foldLabels(labels)
				continue
			}

			out[field] = fold(e)
		}

		return out
	case []any:
		for i := range t {
			t[i] = fold(t[i])
		}

		return t
	case string:
		return strings.ToLower(t)
	}

	return v
}

func foldLabels(labels map[string]any) map[string]any {
	out := make(map[string]any, len(labels))
	for k, v := range labels {
		out[strings.ToLower(k)] = fold(v)
	}

	return out
}

func onlyFields(n node, allowed map[string]bool) bool {
	var children []node

	switch t := n.(type) {
	case andNode:
		children = t
	case orNode:
		children = t
	case notNode:
		children = []node{t.inner}
	case *cmpNode:
		return allowed[t.path[0]]
	}

	for _, c := range children {
		if !onlyFields(c, allowed) {
			return false
		}
	}

	return true
}

// compareTyped orders two timestamps, or two numbers held as a string such as a
// proto3 JSON int64.
func (c *cmpNode) compareTyped(v any) (int, bool) {
	s, ok := v.(string)
	if !c.typed || !ok {
		return 0, false
	}

	if a, err := time.Parse(time.RFC3339Nano, strings.ToUpper(s)); err == nil {
		b, err := time.Parse(time.RFC3339Nano, strings.ToUpper(c.value))

		return a.Compare(b), err == nil
	}

	a, errA := strconv.ParseFloat(s, 64)
	b, errB := strconv.ParseFloat(c.value, 64)

	return cmp.Compare(a, b), errA == nil && errB == nil
}
