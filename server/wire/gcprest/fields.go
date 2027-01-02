package gcprest

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// ErrInvalidFields reports a malformed `fields` partial-response expression.
var ErrInvalidFields = errors.New("invalid field selection")

const fieldsWildcard = "*"

// FieldMask is a parsed `fields` partial-response expression. A nil child
// selects the whole field.
type FieldMask map[string]FieldMask

// ParseFields parses the Google API partial-response grammar: comma-separated
// selectors, "a/b" paths, "a(b,c)" sub-selections and the "*" wildcard.
func ParseFields(expr string) (FieldMask, error) {
	mask := FieldMask{}

	for _, item := range splitTopLevel(expr) {
		if item == "" {
			return nil, ErrInvalidFields
		}

		if err := mask.add(item); err != nil {
			return nil, err
		}
	}

	if len(mask) == 0 {
		return nil, ErrInvalidFields
	}

	return mask, nil
}

func (m FieldMask) add(item string) error {
	var sub FieldMask

	path := item

	if open := strings.IndexByte(item, '('); open >= 0 {
		if !strings.HasSuffix(item, ")") {
			return ErrInvalidFields
		}

		path = item[:open]

		var err error
		if sub, err = ParseFields(item[open+1 : len(item)-1]); err != nil {
			return err
		}
	}

	// A ")" left in the path closes nothing.
	if strings.ContainsRune(path, ')') {
		return ErrInvalidFields
	}

	segs := strings.Split(path, "/")

	node := m

	for i, seg := range segs {
		if seg == "" {
			return ErrInvalidFields
		}

		if i == len(segs)-1 {
			mergeLeaf(node, seg, sub)
			return nil
		}

		child, ok := node[seg]
		if !ok || child == nil {
			if ok {
				return nil // the whole field is already selected
			}

			child = FieldMask{}
			node[seg] = child
		}

		node = child
	}

	return nil
}

func mergeLeaf(node FieldMask, seg string, sub FieldMask) {
	existing, ok := node[seg]

	switch {
	case !ok:
		node[seg] = sub
	case existing == nil:
		// whole field already selected
	case sub == nil:
		node[seg] = nil
	default:
		for k, v := range sub {
			mergeLeaf(existing, k, v)
		}
	}
}

// splitTopLevel splits on commas that are not inside parentheses.
func splitTopLevel(s string) []string {
	var parts []string

	depth, start := 0, 0

	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}

	return append(parts, s[start:])
}

// Apply returns v (a decoded JSON value) reduced to the selected fields.
func (m FieldMask) Apply(v any) any {
	switch val := v.(type) {
	case []any:
		out := make([]any, len(val))
		for i, e := range val {
			out[i] = m.Apply(e)
		}

		return out
	case map[string]any:
		out := make(map[string]any, len(m))

		if _, all := m[fieldsWildcard]; all {
			return val
		}

		for k, sub := range m {
			child, ok := val[k]
			if !ok {
				continue
			}

			if sub == nil {
				out[k] = child
			} else {
				out[k] = sub.Apply(child)
			}
		}

		return out
	default:
		return v
	}
}

// FilterFields marshals v and reduces it to the `fields` selection. An empty
// expression returns the plain encoding.
func FilterFields(v any, expr string) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil || expr == "" {
		return raw, err
	}

	mask, err := ParseFields(expr)
	if err != nil {
		return nil, err
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}

	return json.Marshal(mask.Apply(doc))
}
