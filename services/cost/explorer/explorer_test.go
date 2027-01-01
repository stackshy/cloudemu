package explorer_test

import (
	"context"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cost"
	"github.com/stackshy/cloudemu/v2/services/cost/explorer"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type inventory []resourcediscovery.Resource

func (i inventory) ListAll(context.Context) ([]resourcediscovery.Resource, error) { return i, nil }

func newExplorer(comms ...cost.Commitment) *explorer.Explorer {
	return explorer.New(inventory{{
		Provider: "aws", Service: resourcediscovery.ServiceCompute, Type: resourcediscovery.TypeInstance,
		ID: "i-1", Region: "us-east-1", SKU: "t3.micro",
	}}, func(context.Context, time.Time, time.Time) ([]cost.Commitment, error) { return comms, nil }, "123456789012")
}

func june() *explorer.DateInterval {
	return &explorer.DateInterval{Start: "2024-06-10", End: "2024-06-12"}
}

func TestRefusedRequests(t *testing.T) {
	ctx := context.Background()
	x := newExplorer()
	zero, bad := 0, "!"

	coverage := func(in explorer.SavingsPlansCoverageInput) func() error {
		in.TimePeriod = june()
		return func() error { _, err := x.GetSavingsPlansCoverage(ctx, &in); return err }
	}
	filter := func(e explorer.Expression) func() error {
		return coverage(explorer.SavingsPlansCoverageInput{Filter: &e})
	}

	for message, call := range map[string]func() error{
		"TimePeriod is required": func() error { _, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{}); return err },
		"TimePeriod End must be after Start": func() error {
			_, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{
				TimePeriod: &explorer.DateInterval{Start: "2024-06-12", End: "2024-06-10"},
			})
			return err
		},
		`Granularity "HOURLY" is not supported for a forecast; use DAILY or MONTHLY`: func() error {
			_, err := x.GetCostForecast(ctx, &explorer.CostForecastInput{TimePeriod: june(), Granularity: "HOURLY"})
			return err
		},
		`Granularity "HOURLY" is not supported; use DAILY or MONTHLY`: coverage(explorer.SavingsPlansCoverageInput{Granularity: "HOURLY"}),
		"Granularity can't be set if GroupBy is set": coverage(explorer.SavingsPlansCoverageInput{
			Granularity: "DAILY", GroupBy: []explorer.GroupDefinition{{Type: "DIMENSION", Key: "REGION"}},
		}),
		`Metric "x" is not supported; the only valid value is SpendCoveredBySavingsPlans`: coverage(
			explorer.SavingsPlansCoverageInput{Metrics: []string{"x"}}),
		`SortBy Key "x" is not supported by this operation`: coverage(
			explorer.SavingsPlansCoverageInput{SortBy: &explorer.SortDefinition{Key: "x"}}),
		"MaxResults must be at least 1":                     coverage(explorer.SavingsPlansCoverageInput{MaxResults: &zero}),
		"The NextToken is invalid.":                         coverage(explorer.SavingsPlansCoverageInput{NextToken: &bad}),
		"Only AND of Dimensions is supported in the Filter": filter(explorer.Expression{Or: []explorer.Expression{{}}}),
		`Filter dimension "AZ" is not supported by this operation`: filter(
			explorer.Expression{Dimensions: &explorer.DimensionFilter{Key: "AZ"}}),
		`Filter dimension "REGION" requires Values`: filter(
			explorer.Expression{Dimensions: &explorer.DimensionFilter{Key: "REGION"}}),
		`DataType "x" is not supported`: func() error {
			_, err := x.GetSavingsPlansUtilizationDetails(ctx, &explorer.SavingsPlansUtilizationDetailsInput{
				TimePeriod: june(), DataType: []string{"x"},
			})
			return err
		},
	} {
		err := call()
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", message, err)
		assert.Equal(t, message, cerrors.Message(err))
	}

	_, err := x.GetSavingsPlansUtilization(ctx, &explorer.SavingsPlansUtilizationInput{TimePeriod: june()})
	assert.Equal(t, explorer.ReasonDataUnavailable, cerrors.ReasonOf(err))

	err = filter(explorer.Expression{ProductAttributes: &struct{}{}})()
	assert.True(t, cerrors.IsInvalidArgument(err))
	assert.Equal(t, "Only AND of Dimensions is supported in the Filter", cerrors.Message(err))

	_, err = explorer.New(inventory{}, nil, "").GetSavingsPlansCoverage(ctx,
		&explorer.SavingsPlansCoverageInput{TimePeriod: june()})
	assert.Equal(t, cerrors.Unimplemented, cerrors.GetCode(err), "without Savings Plans")
}

func TestReports(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	x := newExplorer(cost.Commitment{
		ID: "sp-1", Start: start, End: start.AddDate(1, 0, 0), HourlyCommitmentUSD: 0.01,
		Attributes: map[string]string{cost.AttrPaymentOption: "NO_UPFRONT"},
	})

	usage, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{TimePeriod: june(), Granularity: "DAILY"})
	require.NoError(t, err)
	require.Len(t, usage.ResultsByTime, 2)
	assert.Contains(t, usage.ResultsByTime[0].Total, "UnblendedCost")

	details, err := x.GetSavingsPlansUtilizationDetails(ctx, &explorer.SavingsPlansUtilizationDetailsInput{TimePeriod: june()})
	require.NoError(t, err)
	require.Len(t, details.SavingsPlansUtilizationDetails, 1)
	assert.Equal(t, "0.4800000000", details.Total.Utilization.TotalCommitment)

	values, err := x.GetDimensionValues(ctx, &explorer.DimensionValuesInput{Dimension: "SERVICE"})
	require.NoError(t, err)
	assert.Equal(t, 1, values.TotalSize)
}

func TestFilter(t *testing.T) {
	ctx := context.Background()
	x := explorer.New(inventory{
		{
			Provider: "aws", Service: resourcediscovery.ServiceCompute, Type: resourcediscovery.TypeInstance,
			ID: "i-east", Region: "us-east-1", SKU: "t3.micro", Tags: map[string]string{"env": "prod"},
		},
		{
			Provider: "aws", Service: resourcediscovery.ServiceCompute, Type: resourcediscovery.TypeInstance,
			ID: "i-west", Region: "eu-west-1", SKU: "t3.medium",
		},
	}, nil, "123456789012")

	all, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{TimePeriod: june(), Granularity: "MONTHLY"})
	require.NoError(t, err)
	require.Len(t, all.ResultsByTime, 1)

	east, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{
		TimePeriod: june(), Granularity: "MONTHLY",
		Filter: &explorer.Expression{Dimensions: &explorer.DimensionFilter{Key: "REGION", Values: []string{"us-east-1"}}},
	})
	require.NoError(t, err)
	assert.NotEqual(t, all.ResultsByTime[0].Total["UnblendedCost"].Amount, east.ResultsByTime[0].Total["UnblendedCost"].Amount)

	west, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{
		TimePeriod: june(), Granularity: "MONTHLY",
		Filter: &explorer.Expression{Dimensions: &explorer.DimensionFilter{Key: "REGION", Values: []string{"eu-west-1"}}},
	})
	require.NoError(t, err)
	assert.NotEqual(t, east.ResultsByTime[0].Total["UnblendedCost"].Amount, west.ResultsByTime[0].Total["UnblendedCost"].Amount)

	tagged, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{
		TimePeriod: june(), Granularity: "MONTHLY",
		Filter: &explorer.Expression{Tags: &explorer.TagFilter{Key: "env", Values: []string{"prod"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, east.ResultsByTime[0].Total["UnblendedCost"].Amount, tagged.ResultsByTime[0].Total["UnblendedCost"].Amount)

	acct, err := x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{
		TimePeriod: june(), Granularity: "MONTHLY",
		Filter: &explorer.Expression{Dimensions: &explorer.DimensionFilter{Key: "LINKED_ACCOUNT", Values: []string{"123456789012"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, all.ResultsByTime[0].Total["UnblendedCost"].Amount, acct.ResultsByTime[0].Total["UnblendedCost"].Amount)

	fc, err := x.GetCostForecast(ctx, &explorer.CostForecastInput{
		TimePeriod: june(), Granularity: "MONTHLY",
		Filter: &explorer.Expression{Tags: &explorer.TagFilter{MatchOptions: []string{"ABSENT"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, west.ResultsByTime[0].Total["UnblendedCost"].Amount, fc.Total.Amount)

	_, err = x.GetCostAndUsage(ctx, &explorer.CostAndUsageInput{
		TimePeriod: june(), Granularity: "MONTHLY",
		Filter: &explorer.Expression{ProductAttributes: &struct{}{}},
	})
	assert.True(t, cerrors.IsInvalidArgument(err))
}
