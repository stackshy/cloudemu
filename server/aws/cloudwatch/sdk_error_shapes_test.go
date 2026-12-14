package cloudwatch_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/smithy-go"
)

// TestSDKTypedErrorsOverCBOR checks that the Go SDK, which talks rpc-v2-cbor,
// gets the modeled error type and the query ErrorCode() for each failure.
func TestSDKTypedErrorsOverCBOR(t *testing.T) {
	client, ctx := newCWClient(t)

	start := time.Now().Add(-time.Hour)
	end := time.Now()

	dims := make([]types.Dimension, 31)
	for i := range dims {
		dims[i] = types.Dimension{Name: aws.String("d" + strconv.Itoa(i)), Value: aws.String("v")}
	}

	tests := []struct {
		name string
		call func(context.Context, *awscw.Client) error
		as   func(error) bool
		code string
	}{
		{
			name: "PutMetricData 31 dimensions",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.PutMetricData(ctx, &awscw.PutMetricDataInput{
					Namespace:  aws.String("App"),
					MetricData: []types.MetricDatum{{MetricName: aws.String("M"), Value: aws.Float64(1), Dimensions: dims}},
				})
				return err
			},
			as:   isErr[*types.InvalidParameterValueException],
			code: "InvalidParameterValue",
		},
		{
			name: "GetMetricStatistics without statistics",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.GetMetricStatistics(ctx, &awscw.GetMetricStatisticsInput{
					Namespace: aws.String("App"), MetricName: aws.String("M"),
					StartTime: &start, EndTime: &end, Period: aws.Int32(60),
				})
				return err
			},
			as:   isErr[*types.MissingRequiredParameterException],
			code: "MissingParameter",
		},
		{
			name: "GetMetricStatistics with both statistic kinds",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.GetMetricStatistics(ctx, &awscw.GetMetricStatisticsInput{
					Namespace: aws.String("App"), MetricName: aws.String("M"),
					StartTime: &start, EndTime: &end, Period: aws.Int32(60),
					Statistics:         []types.Statistic{types.StatisticSum},
					ExtendedStatistics: []string{"p99"},
				})
				return err
			},
			as:   isErr[*types.InvalidParameterCombinationException],
			code: "InvalidParameterCombination",
		},
		{
			name: "PutDashboard body not JSON",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.PutDashboard(ctx, &awscw.PutDashboardInput{
					DashboardName: aws.String("bad"), DashboardBody: aws.String("not json"),
				})
				return err
			},
			as:   isErr[*types.DashboardInvalidInputError],
			code: "InvalidParameterInput",
		},
		{
			name: "GetDashboard missing",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.GetDashboard(ctx, &awscw.GetDashboardInput{DashboardName: aws.String("nope")})
				return err
			},
			as:   isErr[*types.DashboardNotFoundError],
			code: "ResourceNotFound",
		},
		{
			name: "DeleteDashboards missing",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.DeleteDashboards(ctx, &awscw.DeleteDashboardsInput{DashboardNames: []string{"nope"}})
				return err
			},
			as:   isErr[*types.DashboardNotFoundError],
			code: "ResourceNotFound",
		},
		{
			name: "SetAlarmState missing alarm",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.SetAlarmState(ctx, &awscw.SetAlarmStateInput{
					AlarmName: aws.String("nope"), StateValue: types.StateValueAlarm, StateReason: aws.String("r"),
				})
				return err
			},
			as:   isErr[*types.ResourceNotFound],
			code: "ResourceNotFound",
		},
		{
			name: "TagResource missing alarm",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.TagResource(ctx, &awscw.TagResourceInput{
					ResourceARN: aws.String("arn:aws:cloudwatch:us-east-1:123456789012:alarm:nope"),
					Tags:        []types.Tag{{Key: aws.String("k"), Value: aws.String("v")}},
				})
				return err
			},
			as:   isErr[*types.ResourceNotFoundException],
			code: "ResourceNotFoundException",
		},
		{
			name: "PutMetricAlarm bad period has no modeled shape",
			call: func(ctx context.Context, c *awscw.Client) error {
				_, err := c.PutMetricAlarm(ctx, &awscw.PutMetricAlarmInput{
					AlarmName: aws.String("a"), Namespace: aws.String("App"), MetricName: aws.String("M"),
					Statistic: types.StatisticSum, ComparisonOperator: types.ComparisonOperatorGreaterThanThreshold,
					Threshold: aws.Float64(1), EvaluationPeriods: aws.Int32(1), Period: aws.Int32(61),
				})
				return err
			},
			as:   isErr[*smithy.GenericAPIError],
			code: "ValidationError",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call(ctx, client)
			if err == nil {
				t.Fatal("expected an error, got nil")
			}

			if !tt.as(err) {
				t.Fatalf("error type: got %T (%v)", unwrapAPIError(err), err)
			}

			var apiErr smithy.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("not a smithy.APIError: %v", err)
			}

			if apiErr.ErrorCode() != tt.code {
				t.Fatalf("ErrorCode() = %q, want %q", apiErr.ErrorCode(), tt.code)
			}
		})
	}
}

func isErr[T error](err error) bool {
	var target T
	return errors.As(err, &target)
}

func unwrapAPIError(err error) error {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}

	return err
}
