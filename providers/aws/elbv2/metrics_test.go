package elbv2

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type metricsEnv struct {
	m  *Mock
	cw *cloudwatch.Mock
	fc *config.FakeClock
}

func newMetricsEnv() *metricsEnv {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))
	m := New(opts)
	cw := cloudwatch.New(opts)
	m.SetMonitoring(cw)

	return &metricsEnv{m: m, cw: cw, fc: fc}
}

// setup creates a load balancer of lbType, a target group with two registered
// targets and a listener forwarding to it.
func (e *metricsEnv) setup(t *testing.T, lbType, proto string) (*driver.LBInfo, *driver.TargetGroupInfo) {
	t.Helper()

	ctx := context.Background()

	lb, err := e.m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "my-lb", Type: lbType, Scheme: "internet-facing"})
	if err != nil {
		t.Fatal(err)
	}

	tg, err := e.m.CreateTargetGroup(ctx, driver.TargetGroupConfig{Name: "my-tg", Protocol: proto, Port: 80, VPCID: "vpc-1"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = e.m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: proto, Port: 80,
		DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
	}); err != nil {
		t.Fatal(err)
	}

	if err = e.m.RegisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1", Port: 80}, {ID: "i-2", Port: 80}}); err != nil {
		t.Fatal(err)
	}

	return lb, tg
}

func (e *metricsEnv) points(t *testing.T, ns, metric string, dims map[string]string) []float64 {
	t.Helper()

	res, err := e.cw.GetMetricData(context.Background(), mondriver.GetMetricInput{
		Namespace: ns, MetricName: metric, Dimensions: dims,
		StartTime: e.fc.Now().Add(-time.Hour), EndTime: e.fc.Now().Add(time.Minute), Period: 60, Stat: "Maximum",
	})
	if err != nil {
		t.Fatal(err)
	}

	return res.Values
}

func TestLoadBalancerARNFormat(t *testing.T) {
	e := newMetricsEnv()
	lb, tg := e.setup(t, "application", "HTTP")

	if !regexp.MustCompile(`:loadbalancer/app/my-lb/[0-9a-f]{16}$`).MatchString(lb.ARN) {
		t.Errorf("LB ARN = %q, want loadbalancer/app/<name>/<16 hex>", lb.ARN)
	}

	if !regexp.MustCompile(`:targetgroup/my-tg/[0-9a-f]{16}$`).MatchString(tg.ARN) {
		t.Errorf("TG ARN = %q, want targetgroup/<name>/<16 hex>", tg.ARN)
	}

	nlb, err := e.m.CreateLoadBalancer(context.Background(), driver.LBConfig{Name: "n", Type: "network"})
	if err != nil {
		t.Fatal(err)
	}

	if !regexp.MustCompile(`:loadbalancer/net/n/[0-9a-f]{16}$`).MatchString(nlb.ARN) {
		t.Errorf("NLB ARN = %q", nlb.ARN)
	}
}

func TestALBMetricsEmitted(t *testing.T) {
	e := newMetricsEnv()
	lb, tg := e.setup(t, "application", "HTTP")

	lbDim := arnSuffix(lb.ARN, "loadbalancer/", false)
	tgDim := arnSuffix(tg.ARN, "targetgroup/", true)

	if lbDim[:7] != "app/my-" || tgDim[:15] != "targetgroup/my-" {
		t.Fatalf("dimension formats: LoadBalancer=%q TargetGroup=%q", lbDim, tgDim)
	}

	lbDims := map[string]string{"LoadBalancer": lbDim}

	// Create backfills five one-minute datapoints.
	if got := len(e.points(t, "AWS/ApplicationELB", "RequestCount", lbDims)); got != backfillPoints {
		t.Errorf("RequestCount points = %d, want %d", got, backfillPoints)
	}

	for _, metric := range []string{"HTTPCode_ELB_5XX_Count", "TargetResponseTime", "ActiveConnectionCount", "ProcessedBytes"} {
		if len(e.points(t, "AWS/ApplicationELB", metric, lbDims)) == 0 {
			t.Errorf("no %s datapoints", metric)
		}
	}

	hostDims := map[string]string{"TargetGroup": tgDim, "LoadBalancer": lbDim}

	healthy := e.points(t, "AWS/ApplicationELB", "HealthyHostCount", hostDims)
	if len(healthy) == 0 || healthy[len(healthy)-1] != 2 {
		t.Errorf("HealthyHostCount = %v, want last 2", healthy)
	}

	unhealthy := e.points(t, "AWS/ApplicationELB", "UnHealthyHostCount", hostDims)
	if len(unhealthy) == 0 || unhealthy[len(unhealthy)-1] != 0 {
		t.Errorf("UnHealthyHostCount = %v, want last 0", unhealthy)
	}

	if len(e.points(t, "AWS/NetworkELB", "ActiveFlowCount", lbDims)) != 0 {
		t.Error("an ALB must not publish under AWS/NetworkELB")
	}
}

func TestEmptyTypePublishesApplicationMetrics(t *testing.T) {
	e := newMetricsEnv()

	lb, err := e.m.CreateLoadBalancer(context.Background(), driver.LBConfig{Name: "untyped-lb", Scheme: "internet-facing"})
	if err != nil {
		t.Fatal(err)
	}

	lbDims := map[string]string{"LoadBalancer": arnSuffix(lb.ARN, "loadbalancer/", false)}

	if got := len(e.points(t, "AWS/ApplicationELB", "RequestCount", lbDims)); got != backfillPoints {
		t.Errorf("RequestCount points = %d, want %d", got, backfillPoints)
	}

	if len(e.points(t, "AWS/NetworkELB", "ActiveFlowCount", lbDims)) != 0 {
		t.Error("an untyped LB must not publish under AWS/NetworkELB")
	}
}

func TestNLBMetricsEmitted(t *testing.T) {
	e := newMetricsEnv()
	lb, tg := e.setup(t, "network", "TCP")

	lbDims := map[string]string{"LoadBalancer": arnSuffix(lb.ARN, "loadbalancer/", false)}

	for _, metric := range []string{"ActiveFlowCount", "NewFlowCount", "ProcessedBytes"} {
		if len(e.points(t, "AWS/NetworkELB", metric, lbDims)) == 0 {
			t.Errorf("no %s datapoints", metric)
		}
	}

	hostDims := map[string]string{"TargetGroup": arnSuffix(tg.ARN, "targetgroup/", true), "LoadBalancer": lbDims["LoadBalancer"]}

	healthy := e.points(t, "AWS/NetworkELB", "HealthyHostCount", hostDims)
	if len(healthy) == 0 || healthy[len(healthy)-1] != 2 {
		t.Errorf("HealthyHostCount = %v, want last 2", healthy)
	}
}

func TestAvailabilityZoneDimension(t *testing.T) {
	e := newMetricsEnv()
	e.m.SetSubnetResolver(fakeZones{"subnet-a": "us-east-1a", "subnet-b": "us-east-1b"})

	lb, err := e.m.CreateLoadBalancer(context.Background(), driver.LBConfig{
		Name: "az-lb", Type: "application", Subnets: []string{"subnet-a", "subnet-b"},
	})
	if err != nil {
		t.Fatal(err)
	}

	lbDim := arnSuffix(lb.ARN, "loadbalancer/", false)

	for _, az := range []string{"us-east-1a", "us-east-1b"} {
		got := e.points(t, "AWS/ApplicationELB", "ProcessedBytes", map[string]string{"LoadBalancer": lbDim, "AvailabilityZone": az})
		if len(got) == 0 {
			t.Errorf("no ProcessedBytes datapoints for zone %s", az)
		}
	}
}

func TestHealthyHostCountFollowsTargets(t *testing.T) {
	e := newMetricsEnv()
	lb, tg := e.setup(t, "application", "HTTP")
	ctx := context.Background()

	hostDims := map[string]string{"TargetGroup": arnSuffix(tg.ARN, "targetgroup/", true), "LoadBalancer": arnSuffix(lb.ARN, "loadbalancer/", false)}
	last := func(metric string) float64 {
		v := e.points(t, "AWS/ApplicationELB", metric, hostDims)
		return v[len(v)-1]
	}

	e.fc.Advance(time.Minute)

	if err := e.m.SetTargetHealth(ctx, tg.ARN, "i-2", "unhealthy"); err != nil {
		t.Fatal(err)
	}

	if last("HealthyHostCount") != 1 || last("UnHealthyHostCount") != 1 {
		t.Errorf("after unhealthy: healthy=%v unhealthy=%v, want 1 and 1", last("HealthyHostCount"), last("UnHealthyHostCount"))
	}

	e.fc.Advance(time.Minute)

	if err := e.m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1"}, {ID: "i-2"}}); err != nil {
		t.Fatal(err)
	}

	if last("HealthyHostCount") != 0 || last("UnHealthyHostCount") != 0 {
		t.Errorf("after deregister: healthy=%v unhealthy=%v, want 0 and 0", last("HealthyHostCount"), last("UnHealthyHostCount"))
	}
}

func TestHealthyHostCountAlarmEvaluates(t *testing.T) {
	e := newMetricsEnv()
	lb, tg := e.setup(t, "application", "HTTP")
	ctx := context.Background()

	err := e.cw.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "no-healthy-hosts", Namespace: "AWS/ApplicationELB", MetricName: "HealthyHostCount",
		Dimensions: map[string]string{
			"TargetGroup":  arnSuffix(tg.ARN, "targetgroup/", true),
			"LoadBalancer": arnSuffix(lb.ARN, "loadbalancer/", false),
		},
		ComparisonOperator: "LessThanThreshold", Threshold: 1, Period: 60, EvaluationPeriods: 1, Stat: "Minimum",
	})
	if err != nil {
		t.Fatal(err)
	}

	state := func() string {
		a, derr := e.cw.DescribeAlarms(ctx, []string{"no-healthy-hosts"})
		if derr != nil || len(a) != 1 {
			t.Fatalf("DescribeAlarms: %v %v", a, derr)
		}

		return a[0].State
	}

	e.fc.Advance(time.Minute)
	e.m.Tick(context.Background(), e.fc.Now())

	if got := state(); got != "OK" {
		t.Fatalf("with healthy targets alarm = %s, want OK", got)
	}

	e.fc.Advance(2 * time.Minute)

	if err = e.m.DeregisterTargets(ctx, tg.ARN, []driver.Target{{ID: "i-1"}, {ID: "i-2"}}); err != nil {
		t.Fatal(err)
	}

	if got := state(); got != "ALARM" {
		t.Fatalf("after deregistering every target alarm = %s, want ALARM", got)
	}
}

func TestTickPublishesOncePerMinute(t *testing.T) {
	e := newMetricsEnv()
	lb, _ := e.setup(t, "application", "HTTP")
	lbDims := map[string]string{"LoadBalancer": arnSuffix(lb.ARN, "loadbalancer/", false)}

	before := len(e.points(t, "AWS/ApplicationELB", "RequestCount", lbDims))

	if e.m.Tick(context.Background(), e.fc.Now().Add(10*time.Second)) {
		t.Error("Tick published inside the sample interval")
	}

	e.fc.Advance(time.Minute)

	if !e.m.Tick(context.Background(), e.fc.Now()) {
		t.Fatal("Tick published nothing a minute later")
	}

	if after := len(e.points(t, "AWS/ApplicationELB", "RequestCount", lbDims)); after != before+1 {
		t.Errorf("RequestCount points %d -> %d, want one more", before, after)
	}
}

func TestDeleteLoadBalancerPublishesZeros(t *testing.T) {
	e := newMetricsEnv()
	lb, tg := e.setup(t, "application", "HTTP")

	e.fc.Advance(time.Minute)

	if err := e.m.DeleteLoadBalancer(context.Background(), lb.ARN); err != nil {
		t.Fatal(err)
	}

	hostDims := map[string]string{"TargetGroup": arnSuffix(tg.ARN, "targetgroup/", true), "LoadBalancer": arnSuffix(lb.ARN, "loadbalancer/", false)}
	healthy := e.points(t, "AWS/ApplicationELB", "HealthyHostCount", hostDims)

	if len(healthy) == 0 || healthy[len(healthy)-1] != 0 {
		t.Errorf("HealthyHostCount after delete = %v, want last 0", healthy)
	}

	if e.m.Tick(context.Background(), e.fc.Now().Add(time.Hour)) {
		t.Error("a deleted load balancer must not be sampled again")
	}
}

func TestNoMonitoringIsSilent(t *testing.T) {
	m := newTestMock()
	createTestLB(m)

	if m.Tick(context.Background(), time.Now()) {
		t.Error("Tick published without a monitoring backend")
	}
}

// fakeZones resolves subnet IDs to fixed zones.
type fakeZones map[string]string

func (f fakeZones) DescribeSubnets(_ context.Context, ids []string) ([]netdriver.SubnetInfo, error) {
	out := make([]netdriver.SubnetInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, netdriver.SubnetInfo{ID: id, VPCID: "vpc-1", AvailabilityZone: f[id]})
	}

	return out, nil
}
