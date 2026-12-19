package elbv2_test

import (
	"context"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

type elbCWEnv struct {
	elb *elb.Client
	cw  *cloudwatch.Client
	fc  *config.FakeClock
	ids []string
}

func newELBCWEnv(t *testing.T) *elbCWEnv {
	t.Helper()

	fc := config.NewFakeClock(time.Now().UTC().Truncate(time.Minute))
	cloud := cloudemu.NewAWS(config.WithClock(fc))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{
		ELB: cloud.ELB, CloudWatch: cloud.CloudWatch, EC2: cloud.EC2, VPC: cloud.VPC,
	}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return &elbCWEnv{
		elb: elb.NewFromConfig(cfg, func(o *elb.Options) { o.BaseEndpoint = aws.String(ts.URL) }),
		cw:  cloudwatch.NewFromConfig(cfg, func(o *cloudwatch.Options) { o.BaseEndpoint = aws.String(ts.URL) }),
		fc:  fc,
	}
}

// build creates a load balancer of lbType with a target group, a listener and two
// targets, and returns the CloudWatch dimension values.
func (e *elbCWEnv) build(t *testing.T, lbType elbtypes.LoadBalancerTypeEnum, proto elbtypes.ProtocolEnum) (lbDim, tgDim, tgARN string) {
	t.Helper()

	ctx := context.Background()
	ids := launchInstances(t, e.elb, 2)
	e.ids = ids

	lb, err := e.elb.CreateLoadBalancer(ctx, &elb.CreateLoadBalancerInput{
		Name: aws.String("metrics-lb"), Type: lbType, Subnets: []string{"subnet-a", "subnet-b"},
	})
	if err != nil {
		t.Fatalf("CreateLoadBalancer: %v", err)
	}

	tg, err := e.elb.CreateTargetGroup(ctx, &elb.CreateTargetGroupInput{
		Name: aws.String("metrics-tg"), Protocol: proto, Port: aws.Int32(80), VpcId: aws.String("vpc-1"),
	})
	if err != nil {
		t.Fatalf("CreateTargetGroup: %v", err)
	}

	lbARN := aws.ToString(lb.LoadBalancers[0].LoadBalancerArn)
	tgARN = aws.ToString(tg.TargetGroups[0].TargetGroupArn)

	if _, err = e.elb.CreateListener(ctx, &elb.CreateListenerInput{
		LoadBalancerArn: aws.String(lbARN), Protocol: proto, Port: aws.Int32(80),
		DefaultActions: []elbtypes.Action{{Type: elbtypes.ActionTypeEnumForward, TargetGroupArn: aws.String(tgARN)}},
	}); err != nil {
		t.Fatalf("CreateListener: %v", err)
	}

	if _, err = e.elb.RegisterTargets(ctx, &elb.RegisterTargetsInput{
		TargetGroupArn: aws.String(tgARN),
		Targets:        []elbtypes.TargetDescription{{Id: aws.String(ids[0])}, {Id: aws.String(ids[1])}},
	}); err != nil {
		t.Fatalf("RegisterTargets: %v", err)
	}

	// The dimension values are exactly the ARN suffixes Terraform exposes as
	// arn_suffix.
	lbDim = regexp.MustCompile(`loadbalancer/(.+)$`).FindStringSubmatch(lbARN)[1]
	tgDim = regexp.MustCompile(`(targetgroup/.+)$`).FindStringSubmatch(tgARN)[1]

	return lbDim, tgDim, tgARN
}

func (e *elbCWEnv) series(t *testing.T, ns, metric string, dims ...cwtypes.Dimension) []float64 {
	t.Helper()

	out, err := e.cw.GetMetricData(context.Background(), &cloudwatch.GetMetricDataInput{
		StartTime: aws.Time(e.fc.Now().Add(-time.Hour)),
		EndTime:   aws.Time(e.fc.Now().Add(time.Minute)),
		MetricDataQueries: []cwtypes.MetricDataQuery{{
			Id: aws.String("q"),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{Namespace: aws.String(ns), MetricName: aws.String(metric), Dimensions: dims},
				Period: aws.Int32(60), Stat: aws.String("Maximum"),
			},
		}},
	})
	if err != nil {
		t.Fatalf("GetMetricData(%s): %v", metric, err)
	}

	if len(out.MetricDataResults) != 1 {
		t.Fatalf("GetMetricData(%s) results = %d", metric, len(out.MetricDataResults))
	}

	return out.MetricDataResults[0].Values
}

func dim(name, value string) cwtypes.Dimension {
	return cwtypes.Dimension{Name: aws.String(name), Value: aws.String(value)}
}

func TestSDKALBPublishesCloudWatchMetrics(t *testing.T) {
	e := newELBCWEnv(t)

	lbDim, tgDim, _ := e.build(t, elbtypes.LoadBalancerTypeEnumApplication, elbtypes.ProtocolEnumHttp)

	if !regexp.MustCompile(`^app/metrics-lb/[0-9a-f]{16}$`).MatchString(lbDim) ||
		!regexp.MustCompile(`^targetgroup/metrics-tg/[0-9a-f]{16}$`).MatchString(tgDim) {
		t.Fatalf("dimension formats: LoadBalancer=%q TargetGroup=%q", lbDim, tgDim)
	}

	list, err := e.cw.ListMetrics(context.Background(), &cloudwatch.ListMetricsInput{Namespace: aws.String("AWS/ApplicationELB")})
	if err != nil {
		t.Fatalf("ListMetrics: %v", err)
	}

	listed := map[string]bool{}
	for _, m := range list.Metrics {
		listed[aws.ToString(m.MetricName)] = true
	}

	for _, want := range []string{"RequestCount", "HTTPCode_ELB_5XX_Count", "TargetResponseTime", "ActiveConnectionCount",
		"ProcessedBytes", "HealthyHostCount", "UnHealthyHostCount"} {
		if !listed[want] {
			t.Errorf("ListMetrics AWS/ApplicationELB missing %s (got %v)", want, listed)
		}
	}

	if got := len(e.series(t, "AWS/ApplicationELB", "RequestCount", dim("LoadBalancer", lbDim))); got < 5 {
		t.Errorf("RequestCount datapoints = %d, want the 5 backfilled ones", got)
	}

	if got := len(e.series(t, "AWS/ApplicationELB", "ProcessedBytes",
		dim("LoadBalancer", lbDim), dim("AvailabilityZone", "us-east-1a"))); got != 0 {
		// Subnets are unknown to the networking mock here, so no zone series exists.
		t.Errorf("unexpected AvailabilityZone series: %d points", got)
	}

	healthy := e.series(t, "AWS/ApplicationELB", "HealthyHostCount", dim("TargetGroup", tgDim), dim("LoadBalancer", lbDim))
	if len(healthy) == 0 || healthy[0] != 2 {
		t.Errorf("HealthyHostCount = %v, want latest 2", healthy)
	}
}

func TestSDKNLBPublishesCloudWatchMetrics(t *testing.T) {
	e := newELBCWEnv(t)

	lbDim, tgDim, _ := e.build(t, elbtypes.LoadBalancerTypeEnumNetwork, elbtypes.ProtocolEnumTcp)

	if !regexp.MustCompile(`^net/metrics-lb/[0-9a-f]{16}$`).MatchString(lbDim) {
		t.Fatalf("LoadBalancer dimension = %q", lbDim)
	}

	for _, metric := range []string{"ActiveFlowCount", "NewFlowCount", "ProcessedBytes"} {
		if len(e.series(t, "AWS/NetworkELB", metric, dim("LoadBalancer", lbDim))) == 0 {
			t.Errorf("no AWS/NetworkELB %s datapoints", metric)
		}
	}

	healthy := e.series(t, "AWS/NetworkELB", "HealthyHostCount", dim("TargetGroup", tgDim), dim("LoadBalancer", lbDim))
	if len(healthy) == 0 || healthy[0] != 2 {
		t.Errorf("HealthyHostCount = %v, want latest 2", healthy)
	}

	if len(e.series(t, "AWS/ApplicationELB", "RequestCount", dim("LoadBalancer", lbDim))) != 0 {
		t.Error("an NLB must not publish under AWS/ApplicationELB")
	}
}

func TestSDKHealthyHostCountAlarmChangesState(t *testing.T) {
	e := newELBCWEnv(t)

	ctx := context.Background()
	lbDim, tgDim, tgARN := e.build(t, elbtypes.LoadBalancerTypeEnumApplication, elbtypes.ProtocolEnumHttp)

	if _, err := e.cw.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String("no-healthy-hosts"), Namespace: aws.String("AWS/ApplicationELB"),
		MetricName: aws.String("HealthyHostCount"), Statistic: cwtypes.StatisticMaximum,
		Dimensions:         []cwtypes.Dimension{dim("TargetGroup", tgDim), dim("LoadBalancer", lbDim)},
		ComparisonOperator: cwtypes.ComparisonOperatorLessThanThreshold, Threshold: aws.Float64(1),
		Period: aws.Int32(60), EvaluationPeriods: aws.Int32(1),
	}); err != nil {
		t.Fatalf("PutMetricAlarm: %v", err)
	}

	state := func() cwtypes.StateValue {
		out, err := e.cw.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: []string{"no-healthy-hosts"}})
		if err != nil || len(out.MetricAlarms) != 1 {
			t.Fatalf("DescribeAlarms: %v %v", out, err)
		}

		return out.MetricAlarms[0].StateValue
	}

	if got := state(); got != cwtypes.StateValueOk {
		t.Fatalf("alarm with two healthy targets = %s, want OK", got)
	}

	e.fc.Advance(2 * time.Minute)

	if _, err := e.elb.DeregisterTargets(ctx, &elb.DeregisterTargetsInput{
		TargetGroupArn: aws.String(tgARN),
		Targets:        []elbtypes.TargetDescription{{Id: aws.String(e.ids[0])}, {Id: aws.String(e.ids[1])}},
	}); err != nil {
		t.Fatalf("DeregisterTargets: %v", err)
	}

	if got := state(); got != cwtypes.StateValueAlarm {
		t.Fatalf("alarm after every target deregistered = %s, want ALARM", got)
	}
}
