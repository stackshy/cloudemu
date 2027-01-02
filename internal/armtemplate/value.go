package armtemplate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
)

// decodeJSON decodes data keeping integers as int64, so a template integer
// survives evaluation and re-encoding without becoming a float.
func decodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err //nolint:wrapcheck // surfaced as the JSON syntax error itself
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, invalid("unexpected trailing data after JSON value")
	}

	return normalize(v), nil
}

// DecodeJSON decodes a JSON document the way templates are decoded: integers
// stay int64.
func DecodeJSON(data []byte) (any, error) { return decodeJSON(data) }

func normalize(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}

		f, _ := t.Float64()

		return f
	case map[string]any:
		for k, e := range t {
			t[k] = normalize(e)
		}

		return t
	case []any:
		for i, e := range t {
			t[i] = normalize(e)
		}

		return t
	default:
		return v
	}
}

// toStr renders a value the way ARM string functions do: booleans as True and
// False, objects and arrays as compact JSON.
func toStr(v any) string {
	if s, ok := scalarStr(v); ok {
		return s
	}

	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}

	return string(b)
}

// scalarStr is toStr for a value that is not an object or an array; ok is
// false for those.
func scalarStr(v any) (s string, ok bool) {
	switch t := v.(type) {
	case nil:
		return "", true
	case string:
		return t, true
	case bool:
		if t {
			return "True", true
		}

		return "False", true
	case int64:
		return strconv.FormatInt(t, 10), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	default:
		return "", false
	}
}

func toInt(fn string, v any) (int64, error) {
	switch t := v.(type) {
	case int64:
		return t, nil
	case float64:
		return int64(t), nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		if err != nil {
			return 0, fnError(fn, "the value '"+t+"' is not an integer")
		}

		return i, nil
	default:
		return 0, fnError(fn, "expected an integer argument")
	}
}

func toBool(fn string, v any) (bool, error) {
	switch t := v.(type) {
	case bool:
		return t, nil
	case string:
		switch strings.ToLower(t) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
	}

	return false, fnError(fn, "expected a boolean argument")
}

func isEmpty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	default:
		return false
	}
}

// valuesEqual compares two values deeply; integers and floats of equal value
// are equal.
func valuesEqual(a, b any) bool {
	if ia, ok := a.(int64); ok {
		if ib, ok2 := b.(int64); ok2 {
			return ia == ib
		}
	}

	if fa, ok := asFloat(a); ok {
		if fb, ok2 := asFloat(b); ok2 {
			return fa == fb
		}
	}

	return reflect.DeepEqual(a, b)
}

func asFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case int64:
		return float64(t), true
	case float64:
		return t, true
	default:
		return 0, false
	}
}

// compare orders two numbers or two strings; ok is false for other pairs.
func compare(a, b any) (int, bool) {
	if fa, ok := asFloat(a); ok {
		fb, ok2 := asFloat(b)
		if !ok2 {
			return 0, false
		}

		switch {
		case fa < fb:
			return -1, true
		case fa > fb:
			return 1, true
		default:
			return 0, true
		}
	}

	sa, ok := a.(string)
	sb, ok2 := b.(string)

	if ok && ok2 {
		return strings.Compare(sa, sb), true
	}

	return 0, false
}

// typeName maps a Go value to the ARM output/parameter type name.
func typeName(v any) string {
	switch v.(type) {
	case int64, float64:
		return paramTypes[tInt]
	case bool:
		return paramTypes[tBool]
	case []any:
		return paramTypes[tArray]
	case map[string]any:
		return paramTypes[tObject]
	default:
		return paramTypes[tString]
	}
}

// property reads key from an object, matching exactly first and then
// case-insensitively, as ARM does.
func property(m map[string]any, key string) (any, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}

	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}

	return nil, false
}
