package configquery

import (
	"errors"
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	for expr, want := range map[string]Query{
		"SELECT *": {Fields: ScalarFields()},
		"select ResourceID,\n\ttags\nWHERE resourceType = 'a';": {
			Fields: []string{"resourceId", "tags"}, Where: "resourceType = 'a'", Filtered: true,
		},
		"SELECT arn WHERE": {Fields: []string{"arn"}, Filtered: true},
	} {
		got, err := Parse(expr)
		if err != nil || !slices.Equal(got.Fields, want.Fields) || got.Where != want.Where || got.Filtered != want.Filtered {
			t.Errorf("%q: %+v %v", expr, got, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for expr, want := range map[string]error{
		"":                            ErrNotSelect,
		"DELETE arn":                  ErrNotSelect,
		"SELECT where a = 1":          ErrEmptyProjection,
		"SELECT arn,,tags":            ErrEmptyField,
		"SELECT arn, nope":            ErrUnknownField,
		"SELECT nowhere WHERE a = 1":  ErrUnknownField,
		"SELECT arn wherever a = 'b'": ErrUnknownField,
	} {
		if _, err := Parse(expr); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", expr, err, want)
		}
	}
}
