package gcprest

import (
	"errors"
	"testing"
)

func TestFilterFields(t *testing.T) {
	doc := map[string]any{
		"kind":   "k",
		"name":   "n",
		"nested": map[string]any{"a": 1, "b": 2, "c": map[string]any{"d": 3, "e": 4}},
		"items": []any{
			map[string]any{"name": "x", "size": "1", "extra": true},
			map[string]any{"name": "y", "size": "2", "extra": false},
		},
	}

	tests := []struct {
		expr, want string
	}{
		{"", `{"items":[{"extra":true,"name":"x","size":"1"},{"extra":false,"name":"y","size":"2"}],"kind":"k","name":"n","nested":{"a":1,"b":2,"c":{"d":3,"e":4}}}`},
		{"name", `{"name":"n"}`},
		{"name,kind", `{"kind":"k","name":"n"}`},
		{"nested/a", `{"nested":{"a":1}}`},
		{"nested(a,c/d)", `{"nested":{"a":1,"c":{"d":3}}}`},
		{"items(name,size)", `{"items":[{"name":"x","size":"1"},{"name":"y","size":"2"}]}`},
		{"items/name", `{"items":[{"name":"x"},{"name":"y"}]}`},
		{"nested,nested/a", `{"nested":{"a":1,"b":2,"c":{"d":3,"e":4}}}`},
		{"nested(*)", `{"nested":{"a":1,"b":2,"c":{"d":3,"e":4}}}`},
		{"missing", `{}`},
	}

	for _, tc := range tests {
		got, err := FilterFields(doc, tc.expr)
		if err != nil {
			t.Fatalf("%q: %v", tc.expr, err)
		}

		if string(got) != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.expr, got, tc.want)
		}
	}
}

func TestFilterFieldsRejectsMalformed(t *testing.T) {
	for _, expr := range []string{",", "a,", "a(", "a(b", "a//b", "/a", "a()", "(b)", "a)", "a),b", "a(b))", "a)(b)"} {
		if _, err := FilterFields(map[string]any{"a": 1}, expr); !errors.Is(err, ErrInvalidFields) {
			t.Errorf("%q: err = %v, want ErrInvalidFields", expr, err)
		}
	}
}
