package costexplorer_test

import (
	"context"
	"errors"
	"math"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	ce "github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	sp "github.com/aws/aws-sdk-go-v2/service/savingsplans"
	"github.com/aws/smithy-go"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"

	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const spAccount = "123456789012"

type spEnv struct {
	ce    *ce.Client
	sp    *sp.Client
	clock *config.FakeClock
}

// newSPEnv serves Cost Explorer and Savings Plans on one server over a cloud
// with two running t3.micro instances, with the clock at start.
func newSPEnv(t *testing.T, start time.Time) *spEnv {
	t.Helper()

	fc := config.NewFakeClock(start)
	cloud := cloudemu.NewAWS(config.WithClock(fc))

	if _, err := cloud.EC2.RunInstances(context.Background(),
		computedriver.InstanceConfig{ImageID: "ami-1", InstanceType: "t3.micro"}, 2); err != nil {
		t.Fatalf("run instances: %v", err)
	}

	srv := awsserver.New(awsserver.Drivers{
		CostExplorer: cloud.ResourceDiscovery, SavingsPlans: cloud.SavingsPlans, AccountID: spAccount, Region: "us-east-1", Clock: fc,
	})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return &spEnv{
		ce:    ce.NewFromConfig(cfg, func(o *ce.Options) { o.BaseEndpoint = aws.String(ts.URL) }),
		sp:    sp.NewFromConfig(cfg, func(o *sp.Options) { o.BaseEndpoint = aws.String(ts.URL) }),
		clock: fc,
	}
}

func (e *spEnv) buy(t *testing.T, offering, commitment string, upfront *string) string {
	t.Helper()

	out, err := e.sp.CreateSavingsPlan(context.Background(), &sp.CreateSavingsPlanInput{
		SavingsPlanOfferingId: aws.String(offering), Commitment: aws.String(commitment), UpfrontPaymentAmount: upfront,
	})
	if err != nil {
		t.Fatalf("CreateSavingsPlan: %v", err)
	}

	return aws.ToString(out.SavingsPlanId)
}

func period(start, end string) *cetypes.DateInterval {
	return &cetypes.DateInterval{Start: aws.String(start), End: aws.String(end)}
}

func num(t *testing.T, s *string) float64 {
	t.Helper()

	v, err := strconv.ParseFloat(aws.ToString(s), 64)
	if err != nil {
		t.Fatalf("parse %q: %v", aws.ToString(s), err)
	}

	return v
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func errCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}

	return ""
}

var spStart = time.Date(2024, 6, 10, 0, 0, 0, 0, time.UTC)

func TestSDKSavingsPlansCoverageMidWindowPurchase(t *testing.T) {
	ctx := context.Background()
	env := newSPEnv(t, spStart)

	env.buy(t, "sp-offering-compute-1yr-no", "0.01", nil)
	env.clock.Set(time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC))

	out, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
		TimePeriod: period("2024-06-08", "2024-06-14"), Granularity: cetypes.GranularityDaily,
		MaxResults: aws.Int32(100),
	})
	if err != nil {
		t.Fatalf("GetSavingsPlansCoverage: %v", err)
	}

	if len(out.SavingsPlansCoverages) != 6 {
		t.Fatalf("buckets = %d, want 6", len(out.SavingsPlansCoverages))
	}

	for i, c := range out.SavingsPlansCoverages {
		total := num(t, c.Coverage.TotalCost)
		covered := num(t, c.Coverage.SpendCoveredBySavingsPlans)

		if total <= 0 {
			t.Fatalf("bucket %d total = %v, want > 0", i, total)
		}

		if i < 2 {
			if covered != 0 || num(t, c.Coverage.CoveragePercentage) != 0 {
				t.Fatalf("bucket %d covered before purchase = %v", i, covered)
			}

			continue
		}

		if !near(covered, 0.01*24) {
			t.Fatalf("bucket %d covered = %v, want %v", i, covered, 0.24)
		}

		if !near(num(t, c.Coverage.OnDemandCost), total-covered) || !near(num(t, c.Coverage.CoveragePercentage), covered/total*100) {
			t.Fatalf("bucket %d inconsistent: %+v", i, c.Coverage)
		}
	}

	// Only SP-eligible usage (instances) counts: the CE total also bills the
	// instances' root volumes, which Savings Plans never cover.
	all, err := env.ce.GetCostAndUsage(ctx, &ce.GetCostAndUsageInput{
		TimePeriod: period("2024-06-10", "2024-06-11"), Granularity: cetypes.GranularityDaily, Metrics: []string{"UnblendedCost"},
	})
	if err != nil {
		t.Fatalf("GetCostAndUsage: %v", err)
	}

	allTotal := num(t, all.ResultsByTime[0].Total["UnblendedCost"].Amount)
	if elig := num(t, out.SavingsPlansCoverages[2].Coverage.TotalCost); elig >= allTotal {
		t.Fatalf("eligible total %v should be below all-service total %v", elig, allTotal)
	}
}

func TestSDKSavingsPlansCoverageMidWindowExpiry(t *testing.T) {
	ctx := context.Background()
	env := newSPEnv(t, spStart)

	env.buy(t, "sp-offering-compute-1yr-no", "0.01", nil)
	env.clock.Set(time.Date(2025, 7, 1, 0, 0, 0, 0, time.UTC))

	out, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
		TimePeriod: period("2025-06-08", "2025-06-12"), Granularity: cetypes.GranularityDaily,
	})
	if err != nil {
		t.Fatalf("GetSavingsPlansCoverage: %v", err)
	}

	for i, c := range out.SavingsPlansCoverages {
		covered := num(t, c.Coverage.SpendCoveredBySavingsPlans)
		if (i < 2) != (covered > 0) {
			t.Fatalf("bucket %d covered = %v (plan expires 2025-06-10)", i, covered)
		}
	}
}

func TestSDKSavingsPlansCoverageGroupFilterSortPage(t *testing.T) {
	ctx := context.Background()
	env := newSPEnv(t, spStart)

	env.buy(t, "sp-offering-compute-1yr-no", "0.01", nil)
	env.clock.Set(time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC))

	for _, key := range []string{"REGION", "SERVICE", "INSTANCE_FAMILY"} {
		out, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
			TimePeriod: period("2024-06-10", "2024-06-12"),
			GroupBy:    []cetypes.GroupDefinition{{Type: cetypes.GroupDefinitionTypeDimension, Key: aws.String(key)}},
		})
		if err != nil {
			t.Fatalf("group %s: %v", key, err)
		}

		if len(out.SavingsPlansCoverages) != 1 || out.SavingsPlansCoverages[0].Attributes[key] == "" {
			t.Fatalf("group %s = %+v", key, out.SavingsPlansCoverages)
		}

		if !near(num(t, out.SavingsPlansCoverages[0].Coverage.SpendCoveredBySavingsPlans), 0.01*48) {
			t.Fatalf("group %s covered = %s", key, aws.ToString(out.SavingsPlansCoverages[0].Coverage.SpendCoveredBySavingsPlans))
		}
	}

	filter := func(key string, vals ...string) *cetypes.Expression {
		return &cetypes.Expression{Dimensions: &cetypes.DimensionValues{Key: cetypes.Dimension(key), Values: vals}}
	}

	// OR within a dimension, AND across dimensions.
	or, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
		TimePeriod: period("2024-06-10", "2024-06-11"),
		Filter:     filter("INSTANCE_FAMILY", "m5", "t3"),
	})
	if err != nil || num(t, or.SavingsPlansCoverages[0].Coverage.TotalCost) <= 0 {
		t.Fatalf("OR filter: %v %+v", err, or)
	}

	and, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
		TimePeriod: period("2024-06-10", "2024-06-11"),
		Filter: &cetypes.Expression{And: []cetypes.Expression{
			*filter("INSTANCE_FAMILY", "t3"), *filter("REGION", "eu-west-9"),
		}},
	})
	if err != nil || num(t, and.SavingsPlansCoverages[0].Coverage.TotalCost) != 0 {
		t.Fatalf("AND filter: %v %+v", err, and)
	}

	// Pagination and sorting over 3 daily buckets.
	first, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
		TimePeriod: period("2024-06-08", "2024-06-11"), Granularity: cetypes.GranularityDaily, MaxResults: aws.Int32(2),
		SortBy: &cetypes.SortDefinition{Key: aws.String("CoveragePercentage"), SortOrder: cetypes.SortOrderDescending},
	})
	if err != nil || len(first.SavingsPlansCoverages) != 2 || first.NextToken == nil {
		t.Fatalf("page 1: %v %+v", err, first)
	}

	if num(t, first.SavingsPlansCoverages[0].Coverage.CoveragePercentage) <= 0 {
		t.Fatalf("descending sort should lead with the covered day: %+v", first.SavingsPlansCoverages[0])
	}

	second, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
		TimePeriod: period("2024-06-08", "2024-06-11"), Granularity: cetypes.GranularityDaily, MaxResults: aws.Int32(2),
		NextToken: first.NextToken,
		SortBy:    &cetypes.SortDefinition{Key: aws.String("CoveragePercentage"), SortOrder: cetypes.SortOrderDescending},
	})
	if err != nil || len(second.SavingsPlansCoverages) != 1 || second.NextToken != nil {
		t.Fatalf("page 2: %v %+v", err, second)
	}

	_, err = env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{
		TimePeriod: period("2024-06-08", "2024-06-11"), Granularity: cetypes.GranularityDaily, NextToken: aws.String("bogus"),
	})
	var badToken *cetypes.InvalidNextTokenException
	if !errors.As(err, &badToken) {
		t.Fatalf("bad NextToken err = %v, want InvalidNextTokenException", err)
	}
}

func TestSDKSavingsPlansValidation(t *testing.T) {
	ctx := context.Background()
	env := newSPEnv(t, spStart)
	env.clock.Set(time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC))

	dim := func(k string) []cetypes.GroupDefinition {
		return []cetypes.GroupDefinition{{Type: cetypes.GroupDefinitionTypeDimension, Key: aws.String(k)}}
	}
	exprDim := func(k string) *cetypes.Expression {
		return &cetypes.Expression{Dimensions: &cetypes.DimensionValues{Key: cetypes.Dimension(k), Values: []string{"x"}}}
	}

	cases := []struct {
		name string
		in   ce.GetSavingsPlansCoverageInput
	}{
		{"hourly", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-11"), Granularity: cetypes.GranularityHourly}},
		{"end == start", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-10")}},
		{"future end", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-20")}},
		{"start older than 13 months", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2022-01-01", "2022-02-01")}},
		{"granularity with groupby", ce.GetSavingsPlansCoverageInput{
			TimePeriod: period("2024-06-10", "2024-06-11"), Granularity: cetypes.GranularityDaily, GroupBy: dim("REGION")}},
		{"bad groupby key", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-11"), GroupBy: dim("LINKED_ACCOUNT")}},
		{"bad metric", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-11"), Metrics: []string{"UnblendedCost"}}},
		{"filter dim not allowed", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-11"), Filter: exprDim("PAYMENT_OPTION")}},
		{"or filter", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-11"),
			Filter: &cetypes.Expression{Or: []cetypes.Expression{*exprDim("REGION")}}}},
		{"bad sort key", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-11"),
			SortBy: &cetypes.SortDefinition{Key: aws.String("Nope")}}},
		{"max results 0", ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-10", "2024-06-11"), MaxResults: aws.Int32(0)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.ce.GetSavingsPlansCoverage(ctx, &tc.in)
			if got := errCode(err); got != "ValidationException" {
				t.Fatalf("code = %q (%v), want ValidationException", got, err)
			}
		})
	}

	// Utilization has no SERVICE filter; Details has no SAVINGS_PLANS_TYPE filter.
	_, err := env.ce.GetSavingsPlansUtilization(ctx, &ce.GetSavingsPlansUtilizationInput{
		TimePeriod: period("2024-06-10", "2024-06-11"), Filter: exprDim("SERVICE")})
	if errCode(err) != "ValidationException" {
		t.Fatalf("utilization SERVICE filter: %v", err)
	}

	_, err = env.ce.GetSavingsPlansUtilizationDetails(ctx, &ce.GetSavingsPlansUtilizationDetailsInput{
		TimePeriod: period("2024-06-10", "2024-06-11"), Filter: exprDim("SAVINGS_PLANS_TYPE")})
	if errCode(err) != "ValidationException" {
		t.Fatalf("details SAVINGS_PLANS_TYPE filter: %v", err)
	}

	// No plans purchased: nothing to report utilization on.
	_, err = env.ce.GetSavingsPlansUtilization(ctx, &ce.GetSavingsPlansUtilizationInput{TimePeriod: period("2024-06-10", "2024-06-11")})

	var unavailable *cetypes.DataUnavailableException
	if !errors.As(err, &unavailable) {
		t.Fatalf("utilization without plans err = %v, want DataUnavailableException", err)
	}

	_, err = env.ce.GetSavingsPlansUtilizationDetails(ctx, &ce.GetSavingsPlansUtilizationDetailsInput{TimePeriod: period("2024-06-10", "2024-06-11")})
	if !errors.As(err, &unavailable) {
		t.Fatalf("details without plans err = %v, want DataUnavailableException", err)
	}
}

func TestSDKSavingsPlansUtilizationAndDetails(t *testing.T) {
	ctx := context.Background()
	env := newSPEnv(t, spStart)

	env.buy(t, "sp-offering-compute-1yr-no", "0.01", nil)
	env.buy(t, "sp-offering-ec2-1yr-partial", "0.02", aws.String("175.2"))

	env.clock.Set(time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC))

	out, err := env.ce.GetSavingsPlansUtilization(ctx, &ce.GetSavingsPlansUtilizationInput{
		TimePeriod: period("2024-06-08", "2024-06-12"), Granularity: cetypes.GranularityDaily,
	})
	if err != nil {
		t.Fatalf("GetSavingsPlansUtilization: %v", err)
	}

	if len(out.SavingsPlansUtilizationsByTime) != 4 {
		t.Fatalf("buckets = %d, want 4", len(out.SavingsPlansUtilizationsByTime))
	}

	u := out.SavingsPlansUtilizationsByTime[0].Utilization
	if num(t, u.TotalCommitment) != 0 || num(t, u.UtilizationPercentage) != 0 {
		t.Fatalf("pre-purchase day utilization = %+v", u)
	}

	day := out.SavingsPlansUtilizationsByTime[2]
	total, used := num(t, day.Utilization.TotalCommitment), num(t, day.Utilization.UsedCommitment)

	if !near(total, (0.01+0.02)*24) || used > total || !near(num(t, day.Utilization.UnusedCommitment), total-used) {
		t.Fatalf("day utilization = %+v", day.Utilization)
	}

	if !near(num(t, day.Savings.OnDemandCostEquivalent), used) || num(t, day.Savings.NetSavings) != 0 {
		t.Fatalf("savings = %+v", day.Savings)
	}

	// Partial upfront: 175.2 over the 1y term = 0.02/h upfront, all of the plan's
	// hourly commitment; the no-upfront plan is all recurring.
	am := day.AmortizedCommitment
	if !near(num(t, am.AmortizedUpfrontCommitment), 0.02*24) || !near(num(t, am.AmortizedRecurringCommitment), 0.01*24) ||
		!near(num(t, am.TotalAmortizedCommitment), total) {
		t.Fatalf("amortized = %+v", am)
	}

	if !near(num(t, out.Total.Utilization.TotalCommitment), 2*total) {
		t.Fatalf("total commitment = %+v", out.Total.Utilization)
	}

	// Filtering to the EC2 Instance plan narrows the commitment pool.
	only, err := env.ce.GetSavingsPlansUtilization(ctx, &ce.GetSavingsPlansUtilizationInput{
		TimePeriod: period("2024-06-10", "2024-06-11"),
		Filter: &cetypes.Expression{Dimensions: &cetypes.DimensionValues{
			Key: cetypes.DimensionSavingsPlansType, Values: []string{"EC2_INSTANCE_SP"}}},
	})
	if err != nil || !near(num(t, only.Total.Utilization.TotalCommitment), 0.02*24) {
		t.Fatalf("type filter: %v %+v", err, only)
	}

	details, err := env.ce.GetSavingsPlansUtilizationDetails(ctx, &ce.GetSavingsPlansUtilizationDetailsInput{
		TimePeriod: period("2024-06-10", "2024-06-12"), MaxResults: aws.Int32(1),
		SortBy: &cetypes.SortDefinition{Key: aws.String("TotalCommitment"), SortOrder: cetypes.SortOrderDescending},
	})
	if err != nil || len(details.SavingsPlansUtilizationDetails) != 1 || details.NextToken == nil {
		t.Fatalf("details page 1: %v %+v", err, details)
	}

	d := details.SavingsPlansUtilizationDetails[0]
	if aws.ToString(d.SavingsPlanArn) == "" || !near(num(t, d.Utilization.TotalCommitment), 0.02*48) {
		t.Fatalf("details[0] = %+v", d)
	}

	if d.Attributes["PaymentOption"] != "PARTIAL_UPFRONT" {
		t.Fatalf("attributes = %v", d.Attributes)
	}
}

// TestSDKSavingsPlansEC2InstancePlanScope: an EC2 Instance plan covers only its
// own instance family, so it covers none of the t3 usage; adding a Compute plan
// covers it.
func TestSDKSavingsPlansEC2InstancePlanScope(t *testing.T) {
	ctx := context.Background()
	env := newSPEnv(t, spStart)

	env.buy(t, "sp-offering-ec2-1yr-partial", "0.5", nil)
	env.clock.Set(time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC))

	cov := func() *ce.GetSavingsPlansCoverageOutput {
		out, err := env.ce.GetSavingsPlansCoverage(ctx, &ce.GetSavingsPlansCoverageInput{TimePeriod: period("2024-06-11", "2024-06-12")})
		if err != nil {
			t.Fatalf("coverage: %v", err)
		}

		return out
	}

	if got := num(t, cov().SavingsPlansCoverages[0].Coverage.SpendCoveredBySavingsPlans); got != 0 {
		t.Fatalf("EC2 Instance plan for another family covered %v of t3 usage, want 0", got)
	}

	util, err := env.ce.GetSavingsPlansUtilization(ctx, &ce.GetSavingsPlansUtilizationInput{TimePeriod: period("2024-06-11", "2024-06-12")})
	if err != nil || num(t, util.Total.Utilization.UsedCommitment) != 0 {
		t.Fatalf("utilization used = %v (%v), want 0", util, err)
	}
}
