package firestore

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func assertInvalid(t *testing.T, err error, want string) {
	t.Helper()

	if !cerrors.IsInvalidArgument(err) || !strings.Contains(cerrors.Message(err), want) {
		t.Errorf("error = %v, want InvalidArgument containing %q", err, want)
	}
}

func TestValidateResourceID(t *testing.T) {
	m := New(config.NewOptions())

	for id, want := range map[string]string{
		"a/b":                     `Resource id "a/b" is invalid because it contains a forward slash (/).`,
		"/":                       "forward slash",
		".":                       `Resource id "." is invalid.`,
		"..":                      `Resource id ".." is invalid.`,
		"__x__":                   "reserved",
		strings.Repeat("d", 1501): "longer than 1500 bytes",
	} {
		assertInvalid(t, m.ValidateResourceID(id), want)
	}

	for _, id := range []string{"a", "a.b", "...", "__id7__", "__x", "a b", `a\b`, "é", strings.Repeat("d", 1500)} {
		if err := m.ValidateResourceID(id); err != nil {
			t.Errorf("valid id %q: %v", id, err)
		}
	}
}

func TestValidateDocument(t *testing.T) {
	m := New(config.NewOptions())
	geo := func(lat, lng float64) any { return firestorevalue.GeoPoint{Latitude: lat, Longitude: lng} }

	for _, tc := range []struct {
		fields map[string]any
		want   string
	}{
		{map[string]any{"": 1}, "Field name cannot be empty."},
		{map[string]any{"__bad__": 1}, `Field name "__bad__" is invalid because it is reserved.`},
		{map[string]any{strings.Repeat("f", 1501): 1}, "longer than 1500 bytes"},
		{map[string]any{"__type__": "__vector__"}, "__type__"},
		{map[string]any{"m": map[string]any{"__type__": "other"}}, `"__type__" in "m"`},
		{map[string]any{"l": []any{map[string]any{"": 1}}}, `Field name in "l[0]" cannot be empty.`},
		{map[string]any{"m": map[string]any{"g": geo(90.5, 0)}}, `Field "m.g" has latitude 90.5`},
		{map[string]any{"g": &firestorevalue.GeoPoint{Latitude: -91}}, `Field "g" has latitude -91`},
		{map[string]any{"l": []any{geo(0, -181)}}, `Field "l[0]" has longitude -181`},
	} {
		assertInvalid(t, m.ValidateDocument(tc.fields), tc.want)
	}

	valid := map[string]any{
		"_a": "x", "__b": nil, "my-field": 1.5, strings.Repeat("f", 1500): true, "g": geo(-90, 180),
		"v": map[string]any{"__type__": "__vector__", "value": []any{1.0}},
	}
	if err := m.ValidateDocument(valid); err != nil {
		t.Errorf("valid document: %v", err)
	}
}

func TestValidateFieldTransforms(t *testing.T) {
	m := New(config.NewOptions())
	transform := func(name string, ops ...driver.FieldTransformOp) []driver.FieldTransform {
		return []driver.FieldTransform{{Path: name, Segments: []string{name}, Ops: ops}}
	}
	op := func(kind string, operand any) driver.FieldTransformOp {
		return driver.FieldTransformOp{Kind: kind, Operand: operand}
	}

	for _, tc := range []struct {
		transforms []driver.FieldTransform
		want       string
	}{
		{transform("n"), "exactly one transform type, got 0"},
		{transform("n", op("increment", int64(1)), op("maximum", int64(1))), "exactly one transform type, got 2"},
		{transform("", op("increment", int64(1))), "cannot be empty"},
		{transform("__n__", op("increment", int64(1))), "__n__"},
		{transform("n", op("increment", "oops")), `The increment transform of field "n" must be an integer or a double value.`},
		{transform("n", op("maximum", nil)), "maximum"},
		{transform("n", op("minimum", true)), "minimum"},
		{transform("n", op("setToServerValue", "BOGUS")), `invalid setToServerValue "BOGUS"; it must be REQUEST_TIME`},
		{transform("n", op("appendMissingElements", []any{firestorevalue.GeoPoint{Latitude: 999}})), `"n[0]" has latitude 999`},
		{transform("n", op("bogus", int64(1))), `unknown type "bogus"`},
	} {
		assertInvalid(t, m.ValidateFieldTransforms(tc.transforms), tc.want)
	}

	for _, valid := range []driver.FieldTransformOp{
		op("increment", int64(1)), op("maximum", 1.5), op("minimum", int64(-1)), op("setToServerValue", "REQUEST_TIME"),
		op("appendMissingElements", []any{}), op("removeAllFromArray", []any{"a"}),
	} {
		if err := m.ValidateFieldTransforms(transform("n", valid)); err != nil {
			t.Errorf("valid %s: %v", valid.Kind, err)
		}
	}
}

func TestValidateAggregations(t *testing.T) {
	m := New(config.NewOptions())
	count := func(alias string, upTo int64) driver.Aggregation {
		return driver.Aggregation{Alias: alias, CountUpTo: &upTo}
	}

	for _, tc := range []struct {
		aggregations []driver.Aggregation
		want         string
	}{
		{[]driver.Aggregation{{Alias: "a"}, count("b", 0)}, "aggregations[1].count.upTo must be greater than zero, got 0"},
		{[]driver.Aggregation{count("a", -3)}, "aggregations[0].count.upTo must be greater than zero, got -3"},
		{[]driver.Aggregation{{Alias: "a"}, {Alias: "a"}}, `aggregations[1]: alias "a" is not unique across all aggregation aliases`},
		{[]driver.Aggregation{{Alias: "a"}, count("a", 0)}, "must be greater than zero"}, // the bound is checked first
	} {
		assertInvalid(t, m.ValidateAggregations(tc.aggregations), tc.want)
	}

	if err := m.ValidateAggregations([]driver.Aggregation{{Alias: "a"}, count("b", 1)}); err != nil {
		t.Errorf("valid aggregations: %v", err)
	}
}
