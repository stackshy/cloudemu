package costexplorer_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	ce "github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/aws/smithy-go"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// newCostExplorerClient stands up an in-process AWS server with two running
// instances (an always-on cost the inventory pricing reports) and returns a
// real Cost Explorer SDK client pointed at it.
func newCostExplorerClient(t *testing.T) *ce.Client {
	t.Helper()

	cloud := cloudemu.NewAWS()

	if _, err := cloud.EC2.RunInstances(context.Background(),
		computedriver.InstanceConfig{ImageID: "ami-1", InstanceType: "t3.micro"}, 2); err != nil {
		t.Fatalf("run instances: %v", err)
	}

	srv := awsserver.New(awsserver.Drivers{CostExplorer: cloud.ResourceDiscovery})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return ce.NewFromConfig(cfg, func(o *ce.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

func amount(t *testing.T, s *string) float64 {
	t.Helper()

	v, err := strconv.ParseFloat(aws.ToString(s), 64)
	if err != nil {
		t.Fatalf("parse amount %q: %v", aws.ToString(s), err)
	}

	return v
}

func TestSDKGetCostAndUsageTotal(t *testing.T) {
	ctx := context.Background()
	c := newCostExplorerClient(t)

	out, err := c.GetCostAndUsage(ctx, &ce.GetCostAndUsageInput{
		Granularity: cetypes.GranularityMonthly,
		Metrics:     []string{"UnblendedCost"},
		TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-03-01")},
	})
	if err != nil {
		t.Fatalf("GetCostAndUsage: %v", err)
	}

	if len(out.ResultsByTime) != 2 {
		t.Fatalf("ResultsByTime = %d buckets, want 2 months", len(out.ResultsByTime))
	}

	for _, rbt := range out.ResultsByTime {
		mv, ok := rbt.Total["UnblendedCost"]
		if !ok {
			t.Fatalf("bucket %v missing UnblendedCost total", aws.ToString(rbt.TimePeriod.Start))
		}

		if amount(t, mv.Amount) <= 0 || aws.ToString(mv.Unit) != "USD" {
			t.Fatalf("bucket total = %s %s, want >0 USD", aws.ToString(mv.Amount), aws.ToString(mv.Unit))
		}
	}
}

func TestSDKGetCostAndUsageGroupByService(t *testing.T) {
	ctx := context.Background()
	c := newCostExplorerClient(t)

	out, err := c.GetCostAndUsage(ctx, &ce.GetCostAndUsageInput{
		Granularity: cetypes.GranularityMonthly,
		Metrics:     []string{"UnblendedCost"},
		TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")},
		GroupBy:     []cetypes.GroupDefinition{{Type: cetypes.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")}},
	})
	if err != nil {
		t.Fatalf("GetCostAndUsage grouped: %v", err)
	}

	if len(out.GroupDefinitions) != 1 || aws.ToString(out.GroupDefinitions[0].Key) != "SERVICE" {
		t.Fatalf("GroupDefinitions = %+v, want one SERVICE definition", out.GroupDefinitions)
	}

	if len(out.ResultsByTime) != 1 {
		t.Fatalf("ResultsByTime = %d, want 1 month", len(out.ResultsByTime))
	}

	var found bool

	for _, g := range out.ResultsByTime[0].Groups {
		if len(g.Keys) == 0 {
			t.Fatalf("group with no keys: %+v", g)
		}

		if g.Keys[0] == "Amazon Elastic Compute Cloud - Compute" {
			found = true

			if amount(t, g.Metrics["UnblendedCost"].Amount) <= 0 {
				t.Fatalf("compute group cost = %s, want >0", aws.ToString(g.Metrics["UnblendedCost"].Amount))
			}
		}
	}

	if !found {
		t.Fatalf("no EC2 compute group in %+v", out.ResultsByTime[0].Groups)
	}
}

func TestSDKGetCostForecast(t *testing.T) {
	ctx := context.Background()
	c := newCostExplorerClient(t)

	out, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
		Granularity: cetypes.GranularityMonthly,
		Metric:      cetypes.MetricUnblendedCost,
		TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-04-01")},
	})
	if err != nil {
		t.Fatalf("GetCostForecast: %v", err)
	}

	if out.Total == nil || amount(t, out.Total.Amount) <= 0 {
		t.Fatalf("forecast Total = %v, want >0", out.Total)
	}

	if len(out.ForecastResultsByTime) != 3 {
		t.Fatalf("ForecastResultsByTime = %d, want 3 months", len(out.ForecastResultsByTime))
	}
}

// TestSDKGetCostForecastRejectsHourly proves GetCostForecast rejects the
// HOURLY granularity with a ValidationException: unlike GetCostAndUsage, AWS
// only supports DAILY and MONTHLY forecasts.
func TestSDKGetCostForecastRejectsHourly(t *testing.T) {
	ctx := context.Background()
	c := newCostExplorerClient(t)

	_, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
		Granularity: cetypes.GranularityHourly,
		Metric:      cetypes.MetricUnblendedCost,
		TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-01-02")},
	})
	if err == nil {
		t.Fatal("expected error for HOURLY forecast granularity")
	}

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "ValidationException" {
		t.Fatalf("HOURLY forecast error = %v, want ValidationException", err)
	}
}

// TestSDKGetCostAndUsageUngroupedGroupsIsEmpty proves an ungrouped
// GetCostAndUsage result carries an empty Groups list (matching real Cost
// Explorer), not a nil/absent one.
func TestSDKGetCostAndUsageUngroupedGroupsIsEmpty(t *testing.T) {
	ctx := context.Background()
	c := newCostExplorerClient(t)

	out, err := c.GetCostAndUsage(ctx, &ce.GetCostAndUsageInput{
		Granularity: cetypes.GranularityMonthly,
		Metrics:     []string{"UnblendedCost"},
		TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")},
	})
	if err != nil {
		t.Fatalf("GetCostAndUsage: %v", err)
	}

	if len(out.ResultsByTime) != 1 {
		t.Fatalf("ResultsByTime = %d, want 1", len(out.ResultsByTime))
	}

	if out.ResultsByTime[0].Groups == nil {
		t.Fatal("ungrouped ResultByTime.Groups is nil, want an empty (non-nil) slice")
	}
}

func TestSDKGetDimensionValuesService(t *testing.T) {
	ctx := context.Background()
	c := newCostExplorerClient(t)

	out, err := c.GetDimensionValues(ctx, &ce.GetDimensionValuesInput{
		Dimension:  cetypes.DimensionService,
		TimePeriod: &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")},
	})
	if err != nil {
		t.Fatalf("GetDimensionValues: %v", err)
	}

	var found bool

	for _, dv := range out.DimensionValues {
		if aws.ToString(dv.Value) == "Amazon Elastic Compute Cloud - Compute" {
			found = true
		}
	}

	if !found {
		t.Fatalf("SERVICE dimension values %+v missing EC2 compute", out.DimensionValues)
	}
}

// newMultiRegionCostExplorerClient creates an estate spanning two regions
// (us-east-1, eu-west-1) and three billable services (EC2 compute, RDS,
// VPC Elastic IP) wired through AggregatingInventory.
func newMultiRegionCostExplorerClient(t *testing.T) *ce.Client {
	t.Helper()

	ctx := context.Background()
	east := cloudemu.NewAWS()
	west := awsprovider.NewRegional(east.Globals(), config.WithRegion("eu-west-1"))

	if _, err := east.EC2.RunInstances(ctx,
		computedriver.InstanceConfig{ImageID: "ami-1", InstanceType: "t3.micro", Tags: map[string]string{"env": "dev"}}, 1); err != nil {
		t.Fatalf("east RunInstances: %v", err)
	}

	if _, err := east.RDS.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db-east", Engine: "postgres", InstanceClass: "db.t3.micro",
		MasterUsername: "admin", MasterUserPassword: "Password123!",
		Tags: map[string]string{"env": "prod"},
	}); err != nil {
		t.Fatalf("east CreateInstance: %v", err)
	}

	if _, err := west.EC2.RunInstances(ctx,
		computedriver.InstanceConfig{ImageID: "ami-1", InstanceType: "t3.medium"}, 1); err != nil {
		t.Fatalf("west RunInstances: %v", err)
	}

	if _, err := west.VPC.AllocateAddress(ctx, netdriver.ElasticIPConfig{Tags: map[string]string{"team": "net"}}); err != nil {
		t.Fatalf("west AllocateAddress: %v", err)
	}

	inv := awsserver.NewAggregatingInventory(func() []*resourcediscovery.Engine {
		return []*resourcediscovery.Engine{east.ResourceDiscovery, west.ResourceDiscovery}
	})
	srv := awsserver.New(awsserver.Drivers{
		AccountID:    "000000000000",
		CostExplorer: inv,
	})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return ce.NewFromConfig(cfg, func(o *ce.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

func queryMonthlyAmount(t *testing.T, c *ce.Client, filter *cetypes.Expression) float64 {
	t.Helper()

	out, err := c.GetCostAndUsage(context.Background(), &ce.GetCostAndUsageInput{
		Granularity: cetypes.GranularityMonthly,
		Metrics:     []string{"UnblendedCost"},
		TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")},
		Filter:      filter,
	})
	if err != nil {
		t.Fatalf("GetCostAndUsage(filter=%+v): %v", filter, err)
	}

	if len(out.ResultsByTime) != 1 {
		t.Fatalf("ResultsByTime = %d, want 1", len(out.ResultsByTime))
	}

	return amount(t, out.ResultsByTime[0].Total["UnblendedCost"].Amount)
}

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-6
}

func TestSDKGetCostAndUsageFilter(t *testing.T) {
	const (
		svcEC2 = "Amazon Elastic Compute Cloud - Compute"
		svcRDS = "Amazon Relational Database Service"
		svcVPC = "Amazon Virtual Private Cloud"
	)

	c := newMultiRegionCostExplorerClient(t)

	total := queryMonthlyAmount(t, c, nil)
	if total <= 0 {
		t.Fatalf("unfiltered total = %v, want > 0", total)
	}

	t.Run("nil_filter", func(t *testing.T) {
		if got := queryMonthlyAmount(t, c, nil); !approxEqual(got, total) {
			t.Fatalf("nil filter cost = %v, want %v", got, total)
		}
	})

	t.Run("service_only", func(t *testing.T) {
		ec2Only := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}},
		})
		if ec2Only <= 0 || ec2Only >= total {
			t.Fatalf("SERVICE=EC2 cost = %v, want in (0, %v)", ec2Only, total)
		}

		// Explicit MatchOptions EQUALS gives the same result as absent MatchOptions.
		ec2Explicit := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:          cetypes.DimensionService,
				Values:       []string{svcEC2},
				MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionEquals},
			},
		})
		if !approxEqual(ec2Explicit, ec2Only) {
			t.Fatalf("explicit EQUALS = %v, want %v", ec2Explicit, ec2Only)
		}
	})

	t.Run("region_only", func(t *testing.T) {
		eastOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}},
		})
		westOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"eu-west-1"}},
		})
		if eastOnly <= 0 || westOnly <= 0 || !approxEqual(eastOnly+westOnly, total) {
			t.Fatalf("east=%v west=%v total=%v, want east>0, west>0, east+west=total", eastOnly, westOnly, total)
		}
	})

	t.Run("and", func(t *testing.T) {
		eastOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}},
		})
		ec2Only := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}},
		})
		ec2East := queryMonthlyAmount(t, c, &cetypes.Expression{
			And: []cetypes.Expression{
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}}},
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}}},
			},
		})
		if ec2East <= 0 || ec2East >= eastOnly || ec2East >= ec2Only {
			t.Fatalf("And(EC2, us-east-1) = %v, want in (0, min(%v, %v))", ec2East, eastOnly, ec2Only)
		}
	})

	t.Run("and_one_operand", func(t *testing.T) {
		eastOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}},
		})
		andOne := queryMonthlyAmount(t, c, &cetypes.Expression{
			And: []cetypes.Expression{
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}}},
			},
		})
		if !approxEqual(andOne, eastOnly) {
			t.Fatalf("And(1 operand) = %v, want %v", andOne, eastOnly)
		}
	})

	t.Run("or_one_operand", func(t *testing.T) {
		eastOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}},
		})
		orOne := queryMonthlyAmount(t, c, &cetypes.Expression{
			Or: []cetypes.Expression{
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}}},
			},
		})
		if !approxEqual(orOne, eastOnly) {
			t.Fatalf("Or(1 operand) = %v, want %v", orOne, eastOnly)
		}
	})

	t.Run("or", func(t *testing.T) {
		rdsCost := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcRDS}},
		})
		vpcCost := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcVPC}},
		})
		orCost := queryMonthlyAmount(t, c, &cetypes.Expression{
			Or: []cetypes.Expression{
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcRDS}}},
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcVPC}}},
			},
		})
		if !approxEqual(orCost, rdsCost+vpcCost) || orCost >= total {
			t.Fatalf("Or(RDS, VPC) = %v, want %v (< %v)", orCost, rdsCost+vpcCost, total)
		}
	})

	t.Run("not", func(t *testing.T) {
		ec2Only := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}},
		})
		notEC2 := queryMonthlyAmount(t, c, &cetypes.Expression{
			Not: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}},
			},
		})
		if !approxEqual(notEC2, total-ec2Only) || notEC2 <= 0 {
			t.Fatalf("Not(EC2) = %v, want %v", notEC2, total-ec2Only)
		}
	})

	t.Run("values_list_of_2", func(t *testing.T) {
		ec2Only := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}},
		})
		rdsOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcRDS}},
		})
		both := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2, svcRDS}},
		})
		if !approxEqual(both, ec2Only+rdsOnly) || both >= total {
			t.Fatalf("Values=[EC2,RDS] = %v, want %v (< %v)", both, ec2Only+rdsOnly, total)
		}
	})

	t.Run("filter_plus_groupby_service", func(t *testing.T) {
		out, err := c.GetCostAndUsage(context.Background(), &ce.GetCostAndUsageInput{
			Granularity: cetypes.GranularityMonthly,
			Metrics:     []string{"UnblendedCost"},
			TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")},
			GroupBy:     []cetypes.GroupDefinition{{Type: cetypes.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")}},
			Filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}},
			},
		})
		if err != nil {
			t.Fatalf("GetCostAndUsage grouped+filter: %v", err)
		}

		if len(out.GroupDefinitions) != 1 || aws.ToString(out.GroupDefinitions[0].Key) != "SERVICE" {
			t.Fatalf("GroupDefinitions = %+v, want SERVICE", out.GroupDefinitions)
		}

		got := map[string]float64{}
		for _, g := range out.ResultsByTime[0].Groups {
			got[g.Keys[0]] = amount(t, g.Metrics["UnblendedCost"].Amount)
		}

		if len(got) != 2 || got[svcEC2] <= 0 || got[svcRDS] <= 0 || got[svcVPC] != 0 {
			t.Fatalf("grouped filtered services = %v, want only EC2 and RDS (>0)", got)
		}
	})

	t.Run("match_nothing_zero_totals", func(t *testing.T) {
		out, err := c.GetCostAndUsage(context.Background(), &ce.GetCostAndUsageInput{
			Granularity: cetypes.GranularityMonthly,
			Metrics:     []string{"UnblendedCost"},
			TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")},
			Filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"ap-southeast-2"}},
			},
		})
		if err != nil {
			t.Fatalf("GetCostAndUsage match nothing: %v", err)
		}

		if len(out.ResultsByTime) != 1 {
			t.Fatalf("ResultsByTime = %d, want 1", len(out.ResultsByTime))
		}

		mv := out.ResultsByTime[0].Total["UnblendedCost"]
		if amount(t, mv.Amount) != 0 || aws.ToString(mv.Unit) != "USD" {
			t.Fatalf("match nothing total = %s %s, want 0 USD", aws.ToString(mv.Amount), aws.ToString(mv.Unit))
		}

		if out.ResultsByTime[0].Groups == nil || len(out.ResultsByTime[0].Groups) != 0 {
			t.Fatalf("match nothing Groups = %v, want non-nil empty slice", out.ResultsByTime[0].Groups)
		}
	})

	t.Run("match_nothing_groupby_service", func(t *testing.T) {
		out, err := c.GetCostAndUsage(context.Background(), &ce.GetCostAndUsageInput{
			Granularity: cetypes.GranularityMonthly,
			Metrics:     []string{"UnblendedCost"},
			TimePeriod:  &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")},
			GroupBy:     []cetypes.GroupDefinition{{Type: cetypes.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")}},
			Filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"ap-southeast-2"}},
			},
		})
		if err != nil {
			t.Fatalf("GetCostAndUsage match nothing grouped: %v", err)
		}

		if len(out.GroupDefinitions) != 1 || aws.ToString(out.GroupDefinitions[0].Key) != "SERVICE" {
			t.Fatalf("GroupDefinitions = %+v, want SERVICE", out.GroupDefinitions)
		}

		if out.ResultsByTime[0].Groups == nil || len(out.ResultsByTime[0].Groups) != 0 {
			t.Fatalf("match nothing grouped Groups = %v, want non-nil empty slice", out.ResultsByTime[0].Groups)
		}

		if len(out.ResultsByTime[0].Total) != 0 {
			t.Fatalf("match nothing grouped Total = %v, want empty map", out.ResultsByTime[0].Total)
		}
	})

	t.Run("match_options_equals_and_case_sensitive", func(t *testing.T) {
		eastOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}},
		})

		cases := []struct {
			name string
			opts []cetypes.MatchOption
		}{
			{name: "equals_only", opts: []cetypes.MatchOption{cetypes.MatchOptionEquals}},
			{name: "case_sensitive_only", opts: []cetypes.MatchOption{cetypes.MatchOptionCaseSensitive}},
			{name: "equals_and_case_sensitive", opts: []cetypes.MatchOption{cetypes.MatchOptionEquals, cetypes.MatchOptionCaseSensitive}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := queryMonthlyAmount(t, c, &cetypes.Expression{
					Dimensions: &cetypes.DimensionValues{
						Key:          cetypes.DimensionRegion,
						Values:       []string{"us-east-1"},
						MatchOptions: tc.opts,
					},
				})
				if !approxEqual(got, eastOnly) {
					t.Fatalf("MatchOptions=%v cost = %v, want %v", tc.opts, got, eastOnly)
				}
			})
		}

		// Matching is case sensitive.
		wrongCase := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:          cetypes.DimensionRegion,
				Values:       []string{"US-EAST-1"},
				MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionEquals, cetypes.MatchOptionCaseSensitive},
			},
		})
		if wrongCase != 0 {
			t.Fatalf("uppercase region cost = %v, want 0", wrongCase)
		}
	})

	t.Run("record_type", func(t *testing.T) {
		notCreditRefund := queryMonthlyAmount(t, c, &cetypes.Expression{
			Not: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRecordType, Values: []string{"Credit", "Refund"}},
			},
		})
		if !approxEqual(notCreditRefund, total) {
			t.Fatalf("Not(RECORD_TYPE in [Credit, Refund]) = %v, want %v", notCreditRefund, total)
		}

		usageOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRecordType, Values: []string{"Usage"}},
		})
		if !approxEqual(usageOnly, total) {
			t.Fatalf("RECORD_TYPE=Usage = %v, want %v", usageOnly, total)
		}

		creditOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRecordType, Values: []string{"Credit"}},
		})
		if creditOnly != 0 {
			t.Fatalf("RECORD_TYPE=Credit = %v, want 0", creditOnly)
		}
	})

	t.Run("linked_account", func(t *testing.T) {
		match := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionLinkedAccount, Values: []string{"000000000000"}},
		})
		if !approxEqual(match, total) {
			t.Fatalf("LINKED_ACCOUNT=000000000000 = %v, want %v", match, total)
		}

		other := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionLinkedAccount, Values: []string{"111111111111"}},
		})
		if other != 0 {
			t.Fatalf("LINKED_ACCOUNT=111111111111 = %v, want 0", other)
		}
	})

	t.Run("tags", func(t *testing.T) {
		rdsOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcRDS}},
		})
		dev := queryMonthlyAmount(t, c, &cetypes.Expression{
			Tags: &cetypes.TagValues{Key: aws.String("env"), Values: []string{"dev"}},
		})
		if dev <= 0 {
			t.Fatalf("Tags env=dev = %v, want > 0", dev)
		}

		prod := queryMonthlyAmount(t, c, &cetypes.Expression{
			Tags: &cetypes.TagValues{Key: aws.String("env"), Values: []string{"prod"}},
		})
		if !approxEqual(prod, rdsOnly) {
			t.Fatalf("Tags env=prod = %v, want %v", prod, rdsOnly)
		}

		prodExplicit := queryMonthlyAmount(t, c, &cetypes.Expression{
			Tags: &cetypes.TagValues{
				Key:          aws.String("env"),
				Values:       []string{"prod"},
				MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionEquals, cetypes.MatchOptionCaseSensitive},
			},
		})
		if !approxEqual(prodExplicit, rdsOnly) {
			t.Fatalf("Tags env=prod explicit MatchOptions = %v, want %v", prodExplicit, rdsOnly)
		}

		wrongCase := queryMonthlyAmount(t, c, &cetypes.Expression{
			Tags: &cetypes.TagValues{Key: aws.String("env"), Values: []string{"PROD"}},
		})
		if wrongCase != 0 {
			t.Fatalf("Tags env=PROD = %v, want 0", wrongCase)
		}

		absent := queryMonthlyAmount(t, c, &cetypes.Expression{
			Tags: &cetypes.TagValues{Key: aws.String("env"), MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionAbsent}},
		})
		if absent <= 0 || !approxEqual(prod+dev+absent, total) {
			t.Fatalf("Tags env ABSENT = %v (prod=%v, dev=%v, total=%v), want >0 and prod+dev+absent=total",
				absent, prod, dev, total)
		}
	})

	t.Run("tags_absent_without_key", func(t *testing.T) {
		envAbsent := queryMonthlyAmount(t, c, &cetypes.Expression{
			Tags: &cetypes.TagValues{Key: aws.String("env"), MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionAbsent}},
		})
		// The Elastic IP has a tag, but not "env": it is in envAbsent and not in untagged.
		otherTag := queryMonthlyAmount(t, c, &cetypes.Expression{
			Tags: &cetypes.TagValues{Key: aws.String("team"), Values: []string{"net"}},
		})
		if otherTag <= 0 {
			t.Fatalf("Tags team=net = %v, want > 0", otherTag)
		}

		noKey := &cetypes.Expression{
			Tags: &cetypes.TagValues{MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionAbsent}},
		}

		untagged := queryMonthlyAmount(t, c, noKey)
		if untagged <= 0 || !approxEqual(untagged, envAbsent-otherTag) {
			t.Fatalf("Tags ABSENT without Key = %v, want %v", untagged, envAbsent-otherTag)
		}

		tagged := queryMonthlyAmount(t, c, &cetypes.Expression{Not: noKey})
		if !approxEqual(tagged, total-untagged) {
			t.Fatalf("Not(Tags ABSENT without Key) = %v, want %v", tagged, total-untagged)
		}
	})

	t.Run("nested_and_or_not", func(t *testing.T) {
		ec2East := queryMonthlyAmount(t, c, &cetypes.Expression{
			And: []cetypes.Expression{
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}}},
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}}},
			},
		})
		rdsOnly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcRDS}},
		})
		nested := queryMonthlyAmount(t, c, &cetypes.Expression{
			Or: []cetypes.Expression{
				{
					And: []cetypes.Expression{
						{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcEC2}}},
						{Not: &cetypes.Expression{
							Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"eu-west-1"}},
						}},
					},
				},
				{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{svcRDS}}},
			},
		})
		if !approxEqual(nested, ec2East+rdsOnly) || nested >= total {
			t.Fatalf("nested = %v, want %v (< %v)", nested, ec2East+rdsOnly, total)
		}
	})
}

func TestSDKGetCostForecastFilter(t *testing.T) {
	ctx := context.Background()
	c := newMultiRegionCostExplorerClient(t)

	tp := &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-03-01")}

	unfiltered, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
		Granularity: cetypes.GranularityMonthly,
		Metric:      cetypes.MetricUnblendedCost,
		TimePeriod:  tp,
	})
	if err != nil {
		t.Fatalf("GetCostForecast unfiltered: %v", err)
	}

	filtered, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
		Granularity: cetypes.GranularityMonthly,
		Metric:      cetypes.MetricUnblendedCost,
		TimePeriod:  tp,
		Filter: &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"eu-west-1"}},
		},
	})
	if err != nil {
		t.Fatalf("GetCostForecast filtered: %v", err)
	}

	got := amount(t, filtered.Total.Amount)
	wantMax := amount(t, unfiltered.Total.Amount)

	if got <= 0 || got >= wantMax {
		t.Fatalf("filtered forecast Total = %v, want in (0, %v)", got, wantMax)
	}

	westMonthly := queryMonthlyAmount(t, c, &cetypes.Expression{
		Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"eu-west-1"}},
	})
	if !approxEqual(got, 2*westMonthly) {
		t.Fatalf("2-month filtered forecast = %v, want %v", got, 2*westMonthly)
	}

	emptyForecast, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
		Granularity: cetypes.GranularityMonthly,
		Metric:      cetypes.MetricUnblendedCost,
		TimePeriod:  tp,
		Filter: &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"ap-southeast-2"}},
		},
	})
	if err != nil {
		t.Fatalf("GetCostForecast match nothing: %v", err)
	}

	if amount(t, emptyForecast.Total.Amount) != 0 || aws.ToString(emptyForecast.Total.Unit) != "USD" {
		t.Fatalf("empty forecast Total = %s %s, want 0 USD",
			aws.ToString(emptyForecast.Total.Amount), aws.ToString(emptyForecast.Total.Unit))
	}

	t.Run("record_type_and_linked_account_and_tags", func(t *testing.T) {
		fcNotCredit, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
			Granularity: cetypes.GranularityMonthly,
			Metric:      cetypes.MetricUnblendedCost,
			TimePeriod:  tp,
			Filter: &cetypes.Expression{
				Not: &cetypes.Expression{
					Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRecordType, Values: []string{"Credit", "Refund"}},
				},
			},
		})
		if err != nil {
			t.Fatalf("GetCostForecast Not(RECORD_TYPE): %v", err)
		}
		if !approxEqual(amount(t, fcNotCredit.Total.Amount), wantMax) {
			t.Fatalf("forecast Not(RECORD_TYPE) = %v, want %v", amount(t, fcNotCredit.Total.Amount), wantMax)
		}

		fcAcct, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
			Granularity: cetypes.GranularityMonthly,
			Metric:      cetypes.MetricUnblendedCost,
			TimePeriod:  tp,
			Filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionLinkedAccount, Values: []string{"000000000000"}},
			},
		})
		if err != nil {
			t.Fatalf("GetCostForecast LINKED_ACCOUNT match: %v", err)
		}
		if !approxEqual(amount(t, fcAcct.Total.Amount), wantMax) {
			t.Fatalf("forecast LINKED_ACCOUNT match = %v, want %v", amount(t, fcAcct.Total.Amount), wantMax)
		}

		fcOtherAcct, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
			Granularity: cetypes.GranularityMonthly,
			Metric:      cetypes.MetricUnblendedCost,
			TimePeriod:  tp,
			Filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionLinkedAccount, Values: []string{"999999999999"}},
			},
		})
		if err != nil {
			t.Fatalf("GetCostForecast LINKED_ACCOUNT other: %v", err)
		}
		if amount(t, fcOtherAcct.Total.Amount) != 0 {
			t.Fatalf("forecast LINKED_ACCOUNT other = %v, want 0", amount(t, fcOtherAcct.Total.Amount))
		}

		rdsMonthly := queryMonthlyAmount(t, c, &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{"Amazon Relational Database Service"}},
		})
		fcTag, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
			Granularity: cetypes.GranularityMonthly,
			Metric:      cetypes.MetricUnblendedCost,
			TimePeriod:  tp,
			Filter: &cetypes.Expression{
				Tags: &cetypes.TagValues{Key: aws.String("env"), Values: []string{"prod"}},
			},
		})
		if err != nil {
			t.Fatalf("GetCostForecast Tags: %v", err)
		}
		if !approxEqual(amount(t, fcTag.Total.Amount), 2*rdsMonthly) {
			t.Fatalf("forecast Tags env=prod = %v, want %v", amount(t, fcTag.Total.Amount), 2*rdsMonthly)
		}

		untagged := &cetypes.Expression{
			Tags: &cetypes.TagValues{MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionAbsent}},
		}

		fcUntagged, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
			Granularity: cetypes.GranularityMonthly,
			Metric:      cetypes.MetricUnblendedCost,
			TimePeriod:  tp,
			Filter:      untagged,
		})
		if err != nil {
			t.Fatalf("GetCostForecast Tags ABSENT without Key: %v", err)
		}

		if want := 2 * queryMonthlyAmount(t, c, untagged); !approxEqual(amount(t, fcUntagged.Total.Amount), want) {
			t.Fatalf("forecast Tags ABSENT without Key = %v, want %v", amount(t, fcUntagged.Total.Amount), want)
		}
	})
}

func TestSDKCostExplorerFilterValidationErrors(t *testing.T) {
	ctx := context.Background()
	c := newMultiRegionCostExplorerClient(t)
	tp := &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")}

	cases := []struct {
		name    string
		filter  *cetypes.Expression
		wantMsg string
	}{
		{
			name:    "cost_categories_unsupported",
			filter:  &cetypes.Expression{CostCategories: &cetypes.CostCategoryValues{Key: aws.String("team"), Values: []string{"core"}}},
			wantMsg: "Filter by CostCategories is not supported by the emulator",
		},
		{
			name: "unknown_dimension_unsupported",
			filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionAz, Values: []string{"us-east-1a"}},
			},
			wantMsg: `Filter dimension "AZ" is not supported by the emulator; supported dimensions are SERVICE, REGION, RECORD_TYPE, LINKED_ACCOUNT`,
		},
		{
			name: "match_options_contains_unsupported",
			filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{
					Key:          cetypes.DimensionRegion,
					Values:       []string{"us-east-1"},
					MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionContains},
				},
			},
			wantMsg: `MatchOption "CONTAINS" is not supported by the emulator; only EQUALS, CASE_SENSITIVE are supported`,
		},
		{
			name: "match_options_case_insensitive_unsupported",
			filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{
					Key:          cetypes.DimensionRegion,
					Values:       []string{"us-east-1"},
					MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionCaseInsensitive},
				},
			},
			wantMsg: `MatchOption "CASE_INSENSITIVE" is not supported by the emulator; only EQUALS, CASE_SENSITIVE are supported`,
		},
		{
			name: "malformed_two_operators_at_one_level",
			filter: &cetypes.Expression{
				And: []cetypes.Expression{
					{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}}},
					{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionService, Values: []string{"Amazon Relational Database Service"}}},
				},
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"eu-west-1"}},
			},
			wantMsg: "Expression has more than one roots. Only one root operator is allowed for each expression: And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes",
		},
		{
			name:    "malformed_empty_expression",
			filter:  &cetypes.Expression{},
			wantMsg: "Expression must specify one of: And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes",
		},
		{
			name:    "malformed_and_empty_list",
			filter:  &cetypes.Expression{And: []cetypes.Expression{}},
			wantMsg: "And expression must contain one or more Expression objects",
		},
		{
			name:    "malformed_or_empty_list",
			filter:  &cetypes.Expression{Or: []cetypes.Expression{}},
			wantMsg: "Or expression must contain one or more Expression objects",
		},
		{
			name: "malformed_dimensions_no_key",
			filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Values: []string{"us-east-1"}},
			},
			wantMsg: "Dimensions.Key is required",
		},
		{
			name: "malformed_dimensions_no_values",
			filter: &cetypes.Expression{
				Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion},
			},
			wantMsg: `Dimensions.Values is required for dimension "REGION"`,
		},
		{
			name: "malformed_tags_no_key",
			filter: &cetypes.Expression{
				Tags: &cetypes.TagValues{Values: []string{"prod"}},
			},
			wantMsg: "Tags.Key is required",
		},
		{
			name: "malformed_tags_no_values",
			filter: &cetypes.Expression{
				Tags: &cetypes.TagValues{Key: aws.String("env")},
			},
			wantMsg: `Tags.Values is required for tag "env"`,
		},
		{
			name: "malformed_tags_absent_with_values",
			filter: &cetypes.Expression{
				Tags: &cetypes.TagValues{
					Key:          aws.String("env"),
					Values:       []string{"prod"},
					MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionAbsent},
				},
			},
			wantMsg: `Tags.Values must be omitted when MatchOptions contains ABSENT`,
		},
		{
			name: "malformed_tags_absent_with_values_no_key",
			filter: &cetypes.Expression{
				Tags: &cetypes.TagValues{
					Values:       []string{"prod"},
					MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionAbsent},
				},
			},
			wantMsg: `Tags.Values must be omitted when MatchOptions contains ABSENT`,
		},
		{
			name: "tags_match_option_contains_unsupported",
			filter: &cetypes.Expression{
				Tags: &cetypes.TagValues{
					Key:          aws.String("env"),
					Values:       []string{"prod"},
					MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionContains},
				},
			},
			wantMsg: `MatchOption "CONTAINS" is not supported for Tags by the emulator; only EQUALS, ABSENT, CASE_SENSITIVE are supported`,
		},
		{
			name: "or_with_second_branch_unsupported_not_ignored",
			filter: &cetypes.Expression{
				Or: []cetypes.Expression{
					{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}}},
					{CostCategories: &cetypes.CostCategoryValues{Key: aws.String("team"), Values: []string{"core"}}},
				},
			},
			wantMsg: "Filter by CostCategories is not supported by the emulator",
		},
	}

	for _, tc := range cases {
		t.Run("usage_"+tc.name, func(t *testing.T) {
			_, err := c.GetCostAndUsage(ctx, &ce.GetCostAndUsageInput{
				Granularity: cetypes.GranularityMonthly,
				Metrics:     []string{"UnblendedCost"},
				TimePeriod:  tp,
				Filter:      tc.filter,
			})
			if err == nil {
				t.Fatalf("GetCostAndUsage(%s): expected ValidationException, got nil", tc.name)
			}

			var apiErr smithy.APIError
			if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "ValidationException" {
				t.Fatalf("GetCostAndUsage(%s): err = %v, want ValidationException", tc.name, err)
			}

			if apiErr.ErrorMessage() != tc.wantMsg {
				t.Fatalf("GetCostAndUsage(%s): msg = %q, want %q", tc.name, apiErr.ErrorMessage(), tc.wantMsg)
			}
		})

		t.Run("forecast_"+tc.name, func(t *testing.T) {
			_, err := c.GetCostForecast(ctx, &ce.GetCostForecastInput{
				Granularity: cetypes.GranularityMonthly,
				Metric:      cetypes.MetricUnblendedCost,
				TimePeriod:  tp,
				Filter:      tc.filter,
			})
			if err == nil {
				t.Fatalf("GetCostForecast(%s): expected ValidationException, got nil", tc.name)
			}

			var apiErr smithy.APIError
			if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "ValidationException" {
				t.Fatalf("GetCostForecast(%s): err = %v, want ValidationException", tc.name, err)
			}

			if apiErr.ErrorMessage() != tc.wantMsg {
				t.Fatalf("GetCostForecast(%s): msg = %q, want %q", tc.name, apiErr.ErrorMessage(), tc.wantMsg)
			}
		})
	}
}

type errInventory struct{ err error }

func (e errInventory) ListAll(context.Context) ([]resourcediscovery.Resource, error) {
	return nil, e.err
}

func TestSDKCostExplorerFilterInventoryErrorAndWireEmptyLists(t *testing.T) {
	ctx := context.Background()

	t.Run("inventory_error_propagates", func(t *testing.T) {
		srv := awsserver.New(awsserver.Drivers{CostExplorer: errInventory{err: errors.New("boom")}})
		ts := httptest.NewServer(srv)
		t.Cleanup(ts.Close)

		cfg, err := awsconfig.LoadDefaultConfig(ctx,
			awsconfig.WithRegion("us-east-1"),
			awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
			awsconfig.WithRetryMaxAttempts(1),
		)
		if err != nil {
			t.Fatalf("aws config: %v", err)
		}

		c := ce.NewFromConfig(cfg, func(o *ce.Options) { o.BaseEndpoint = aws.String(ts.URL) })
		tp := &cetypes.DateInterval{Start: aws.String("2024-01-01"), End: aws.String("2024-02-01")}

		for _, filter := range []*cetypes.Expression{
			nil,
			{Dimensions: &cetypes.DimensionValues{Key: cetypes.DimensionRegion, Values: []string{"us-east-1"}}},
		} {
			_, err := c.GetCostAndUsage(ctx, &ce.GetCostAndUsageInput{
				Granularity: cetypes.GranularityMonthly,
				Metrics:     []string{"UnblendedCost"},
				TimePeriod:  tp,
				Filter:      filter,
			})
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("GetCostAndUsage(filter=%v) err = %v, want substring %q", filter, err, "boom")
			}

			_, err = c.GetCostForecast(ctx, &ce.GetCostForecastInput{
				Granularity: cetypes.GranularityMonthly,
				Metric:      cetypes.MetricUnblendedCost,
				TimePeriod:  tp,
				Filter:      filter,
			})
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("GetCostForecast(filter=%v) err = %v, want substring %q", filter, err, "boom")
			}
		}
	})

	t.Run("wire_empty_logical_lists_and_multi_root", func(t *testing.T) {
		east := cloudemu.NewAWS()
		srv := awsserver.New(awsserver.Drivers{CostExplorer: east.ResourceDiscovery})
		ts := httptest.NewServer(srv)
		t.Cleanup(ts.Close)

		cases := []struct {
			name    string
			body    string
			wantMsg string
		}{
			{
				name:    "and_empty_array",
				body:    `{"TimePeriod":{"Start":"2024-01-01","End":"2024-02-01"},"Granularity":"MONTHLY","Metrics":["UnblendedCost"],"Filter":{"And":[]}}`,
				wantMsg: "And expression must contain one or more Expression objects",
			},
			{
				name:    "or_empty_array",
				body:    `{"TimePeriod":{"Start":"2024-01-01","End":"2024-02-01"},"Granularity":"MONTHLY","Metrics":["UnblendedCost"],"Filter":{"Or":[]}}`,
				wantMsg: "Or expression must contain one or more Expression objects",
			},
			{
				name:    "multi_root_exact_message",
				body:    `{"TimePeriod":{"Start":"2024-01-01","End":"2024-02-01"},"Granularity":"MONTHLY","Metrics":["UnblendedCost"],"Filter":{"And":[{"Dimensions":{"Key":"REGION","Values":["us-east-1"]}}],"Not":{"Dimensions":{"Key":"REGION","Values":["eu-west-1"]}}}}`,
				wantMsg: "Expression has more than one roots. Only one root operator is allowed for each expression: And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes",
			},
			{
				name:    "product_attributes_alone_unsupported",
				body:    `{"TimePeriod":{"Start":"2024-01-01","End":"2024-02-01"},"Granularity":"MONTHLY","Metrics":["UnblendedCost"],"Filter":{"ProductAttributes":{"Key":"instanceType","Values":["t3.micro"]}}}`,
				wantMsg: "Filter by ProductAttributes is not supported by the emulator",
			},
			{
				name:    "dimensions_and_product_attributes_multi_root",
				body:    `{"TimePeriod":{"Start":"2024-01-01","End":"2024-02-01"},"Granularity":"MONTHLY","Metrics":["UnblendedCost"],"Filter":{"Dimensions":{"Key":"REGION","Values":["us-east-1"]},"ProductAttributes":{"Key":"instanceType","Values":["t3.micro"]}}}`,
				wantMsg: "Expression has more than one roots. Only one root operator is allowed for each expression: And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/", strings.NewReader(tc.body))
				if err != nil {
					t.Fatalf("NewRequest: %v", err)
				}

				req.Header.Set("Content-Type", "application/x-amz-json-1.1")
				req.Header.Set("X-Amz-Target", "AWSInsightsIndexService.GetCostAndUsage")

				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("Do: %v", err)
				}
				defer resp.Body.Close()

				if resp.StatusCode != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400", resp.StatusCode)
				}

				if got := resp.Header.Get("X-Amzn-Errortype"); got != "ValidationException" {
					t.Fatalf("X-Amzn-Errortype = %q, want ValidationException", got)
				}

				var payload struct {
					Message string `json:"Message"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
					t.Fatalf("Decode: %v", err)
				}

				if payload.Message != tc.wantMsg {
					t.Fatalf("Message = %q, want %q", payload.Message, tc.wantMsg)
				}
			})
		}
	})
}
