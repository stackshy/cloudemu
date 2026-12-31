package cost

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const (
	noRootMsg = "Expression must specify one of: And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes"
	manyRoots = "Expression has more than one roots. Only one root operator is allowed for each expression: " +
		"And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes"
)

func testScope() FilterScope {
	return FilterScope{
		AccountID:   "000000000000",
		ServiceName: func(service string) string { return "Amazon " + service },
	}
}

func dimension(key string, values ...string) *FilterValues {
	return &FilterValues{Key: key, Values: values}
}

func TestCompileFilter_NilMatchesEverything(t *testing.T) {
	keep, err := CompileFilter(nil, testScope())
	require.NoError(t, err)
	assert.Nil(t, keep)
}

func TestCompileFilter_Selects(t *testing.T) {
	compute := Line{Service: "compute", Region: "us-east-1", Tags: map[string]string{"env": "prod"}}
	storage := Line{Service: "storage", Region: "eu-west-1", Tags: map[string]string{"env": "", "team": "a"}}
	untagged := Line{Service: "compute", Region: "eu-west-1"}

	east := Expression{Dimensions: dimension("REGION", "us-east-1")}
	west := Expression{Dimensions: dimension("REGION", "eu-west-1")}
	isCompute := Expression{Dimensions: dimension("SERVICE", "Amazon compute")}

	tests := []struct {
		name string
		expr Expression
		want [3]bool // compute, storage, untagged
	}{
		{"service by its display name", isCompute, [3]bool{true, false, true}},
		{"service by its portable name", Expression{Dimensions: dimension("SERVICE", "compute")}, [3]bool{}},
		{"region", west, [3]bool{false, true, true}},
		{"values are alternatives", Expression{Dimensions: dimension("REGION", "us-east-1", "eu-west-1")}, [3]bool{true, true, true}},
		{"values are case-sensitive", Expression{Dimensions: dimension("REGION", "US-EAST-1")}, [3]bool{}},
		{"dimension match options", Expression{Dimensions: &FilterValues{
			Key: "REGION", Values: []string{"us-east-1"}, MatchOptions: []string{"EQUALS", "CASE_SENSITIVE"},
		}}, [3]bool{true, false, false}},
		{"usage records", Expression{Dimensions: dimension("RECORD_TYPE", "Usage")}, [3]bool{true, true, true}},
		{"credit records", Expression{Dimensions: dimension("RECORD_TYPE", "Credit")}, [3]bool{}},
		{"own account", Expression{Dimensions: dimension("LINKED_ACCOUNT", "000000000000")}, [3]bool{true, true, true}},
		{"other account", Expression{Dimensions: dimension("LINKED_ACCOUNT", "111111111111")}, [3]bool{}},
		{"and", Expression{And: []Expression{isCompute, west}}, [3]bool{false, false, true}},
		{"or", Expression{Or: []Expression{isCompute, west}}, [3]bool{true, true, true}},
		{"or of one", Expression{Or: []Expression{east}}, [3]bool{true, false, false}},
		{"not", Expression{Not: &east}, [3]bool{false, true, true}},
		{"nested", Expression{Not: &Expression{And: []Expression{isCompute, east}}}, [3]bool{false, true, true}},
		{"tag value", Expression{Tags: dimension("env", "prod")}, [3]bool{true, false, false}},
		{"empty tag value", Expression{Tags: dimension("env", "")}, [3]bool{false, true, false}},
		{"tag value is case-sensitive", Expression{Tags: dimension("env", "PROD")}, [3]bool{}},
		{"tag absent or empty", Expression{Tags: &FilterValues{Key: "env", MatchOptions: []string{"ABSENT"}}}, [3]bool{false, true, true}},
		{"no tags at all", Expression{Tags: &FilterValues{MatchOptions: []string{"ABSENT"}}}, [3]bool{false, false, true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keep, err := CompileFilter(&tt.expr, testScope())
			require.NoError(t, err)
			assert.Equal(t, tt.want, [3]bool{keep(&compute), keep(&storage), keep(&untagged)})
		})
	}
}

func TestCompileFilter_NoServiceNameComparesPortableService(t *testing.T) {
	keep, err := CompileFilter(&Expression{Dimensions: dimension("SERVICE", "compute")}, FilterScope{})
	require.NoError(t, err)
	assert.True(t, keep(&Line{Service: "compute"}))
	assert.False(t, keep(&Line{Service: "storage"}))
}

func TestCompileFilter_Refuses(t *testing.T) {
	valid := Expression{Dimensions: dimension("REGION", "us-east-1")}

	tests := []struct {
		name string
		expr Expression
		want string
	}{
		{"no root", Expression{}, noRootMsg},
		{"two roots", Expression{Dimensions: valid.Dimensions, Tags: dimension("env", "prod")}, manyRoots},
		{"empty list is a root", Expression{And: []Expression{}, Dimensions: valid.Dimensions}, manyRoots},
		{"unsupported member is a root", Expression{Dimensions: valid.Dimensions, ProductAttributes: true}, manyRoots},
		{"every root", Expression{
			And: []Expression{valid}, Or: []Expression{valid}, Not: &valid, Dimensions: valid.Dimensions,
			Tags: dimension("env", "prod"), CostCategories: true, ProductAttributes: true,
		}, manyRoots},
		{"empty and", Expression{And: []Expression{}}, "And expression must contain one or more Expression objects"},
		{"empty or", Expression{Or: []Expression{}}, "Or expression must contain one or more Expression objects"},
		{"bad operand of and", Expression{And: []Expression{valid, {}}}, noRootMsg},
		{"bad operand of or", Expression{Or: []Expression{valid, {}}}, noRootMsg},
		{"bad operand of not", Expression{Not: &Expression{}}, noRootMsg},
		{"first bad operand wins", Expression{And: []Expression{{CostCategories: true}, {}}},
			"Filter by CostCategories is not supported by the emulator"},
		{"cost categories", Expression{CostCategories: true}, "Filter by CostCategories is not supported by the emulator"},
		{"product attributes", Expression{ProductAttributes: true}, "Filter by ProductAttributes is not supported by the emulator"},
		{"dimension without key", Expression{Dimensions: &FilterValues{}}, "Dimensions.Key is required"},
		{"dimension without values", Expression{Dimensions: &FilterValues{Key: "AZ", MatchOptions: []string{"CONTAINS"}}},
			`Dimensions.Values is required for dimension "AZ"`},
		{"dimension match option before unknown key", Expression{Dimensions: &FilterValues{
			Key: "AZ", Values: []string{"a"}, MatchOptions: []string{"EQUALS", "CONTAINS"},
		}}, `MatchOption "CONTAINS" is not supported by the emulator; only EQUALS, CASE_SENSITIVE are supported`},
		{"absent is for tags only", Expression{Dimensions: &FilterValues{
			Key: "REGION", Values: []string{"a"}, MatchOptions: []string{"ABSENT"},
		}}, `MatchOption "ABSENT" is not supported by the emulator; only EQUALS, CASE_SENSITIVE are supported`},
		{"unknown dimension", Expression{Dimensions: dimension("AZ", "a")}, `Filter dimension "AZ" is not supported by the emulator; ` +
			"supported dimensions are SERVICE, REGION, RECORD_TYPE, LINKED_ACCOUNT"},
		{"tag match option before key", Expression{Tags: &FilterValues{MatchOptions: []string{"ABSENT", "CONTAINS"}}},
			`MatchOption "CONTAINS" is not supported for Tags by the emulator; only EQUALS, ABSENT, CASE_SENSITIVE are supported`},
		{"tag without key", Expression{Tags: &FilterValues{Values: []string{"prod"}}}, "Tags.Key is required"},
		{"tag without values", Expression{Tags: &FilterValues{Key: "env"}}, `Tags.Values is required for tag "env"`},
		{"absent tag with values", Expression{Tags: &FilterValues{
			Key: "env", Values: []string{"prod"}, MatchOptions: []string{"ABSENT"},
		}}, "Tags.Values must be omitted when MatchOptions contains ABSENT"},
		{"absent tag with empty values", Expression{Tags: &FilterValues{
			Values: []string{}, MatchOptions: []string{"ABSENT"},
		}}, "Tags.Values must be omitted when MatchOptions contains ABSENT"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keep, err := CompileFilter(&tt.expr, testScope())
			require.Error(t, err)
			assert.Nil(t, keep)
			assert.True(t, cerrors.IsInvalidArgument(err), "code of %v", err)
			assert.Equal(t, tt.want, cerrors.Message(err))
		})
	}
}

func TestFilteredServiceMonthly(t *testing.T) {
	inv := fakeInventory{res: twoPricedOneFree()}

	all, err := ServiceMonthly(context.Background(), inv)
	require.NoError(t, err)
	require.NotEmpty(t, all)

	unfiltered, err := FilteredServiceMonthly(context.Background(), inv, nil)
	require.NoError(t, err)
	assert.Equal(t, all, unfiltered)

	kept, err := FilteredServiceMonthly(context.Background(), inv, func(l *Line) bool { return l.Service == resourcediscovery.ServiceCompute })
	require.NoError(t, err)
	assert.Equal(t, map[string]float64{resourcediscovery.ServiceCompute: all[resourcediscovery.ServiceCompute]}, kept)

	none, err := FilteredServiceMonthly(context.Background(), inv, func(*Line) bool { return false })
	require.NoError(t, err)
	assert.Empty(t, none)

	boom := errors.New("boom")
	_, err = FilteredServiceMonthly(context.Background(), fakeInventory{err: boom}, nil)
	require.ErrorIs(t, err, boom)
}
