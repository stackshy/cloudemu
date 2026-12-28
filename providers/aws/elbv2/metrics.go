package elbv2

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// CloudWatch metrics for Application and Network Load Balancers
// (https://docs.aws.amazon.com/elasticloadbalancing/latest/application/load-balancer-cloudwatch-metrics.html and
// https://docs.aws.amazon.com/elasticloadbalancing/latest/network/load-balancer-cloudwatch-metrics.html).
//
// Load-balancer metrics carry the LoadBalancer dimension (the ARN suffix after
// "loadbalancer/", for example "app/my-lb/50dc6c495c0c9188"), alone and with
// AvailabilityZone. HealthyHostCount and UnHealthyHostCount carry TargetGroup
// (the ARN suffix "targetgroup/my-tg/73e2d6bc24d8a067") together with
// LoadBalancer, and exist only for target groups a listener forwards to. Gateway
// load balancers publish under AWS/GatewayELB and are not emitted.
//
// There is no real traffic to count, so the traffic metrics report zero; the
// host counts follow the modeled target health. They are published when the
// load balancer is created (with backfill), when its targets or listeners
// change, and once a minute from Tick. Deleting a load balancer publishes zeros.
const (
	namespaceALB = "AWS/ApplicationELB"
	namespaceNLB = "AWS/NetworkELB"

	unitCount   = "Count"
	unitBytes   = "Bytes"
	unitSeconds = "Seconds"

	dimLoadBalancer = "LoadBalancer"
	dimTargetGroup  = "TargetGroup"
	dimZone         = "AvailabilityZone"

	metricProcessedBytes = "ProcessedBytes"
	metricHealthyHosts   = "HealthyHostCount"
	metricUnhealthyHosts = "UnHealthyHostCount"

	lbTypeApplication = "application"
	lbTypeNetwork     = "network"
	lbTypeGateway     = "gateway"

	targetStateUnhealthy = "unhealthy"

	// backfillPoints is how many one-minute datapoints a new load balancer
	// publishes, ending at its creation time, so a query over the recent past
	// finds data straight away (the EC2 mock does the same).
	backfillPoints = 5

	// sampleInterval is how often Tick publishes a load balancer's metrics.
	sampleInterval = time.Minute
)

// lbMetric is one load-balancer-level metric.
type lbMetric struct {
	name string
	unit string
}

//nolint:gochecknoglobals // static metric catalogs.
var (
	albMetrics = []lbMetric{
		{"RequestCount", unitCount},
		{"HTTPCode_ELB_5XX_Count", unitCount},
		{"TargetResponseTime", unitSeconds},
		{"ActiveConnectionCount", unitCount},
		{metricProcessedBytes, unitBytes},
	}
	nlbMetrics = []lbMetric{
		{"ActiveFlowCount", unitCount},
		{"NewFlowCount", unitCount},
		{metricProcessedBytes, unitBytes},
	}
)

// metricsSampler holds the monitoring backend and per-load-balancer sample times.
type metricsSampler struct {
	mu         sync.Mutex
	monitoring mondriver.Monitoring
	lastSample map[string]time.Time // lbARN -> last publication
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.sampler.mu.Lock()
	defer m.sampler.mu.Unlock()

	m.sampler.monitoring = mon
}

func (m *Mock) monitoringBackend() mondriver.Monitoring {
	m.sampler.mu.Lock()
	defer m.sampler.mu.Unlock()

	return m.sampler.monitoring
}

func (m *Mock) markSampled(lbARN string, at time.Time) {
	m.sampler.mu.Lock()
	defer m.sampler.mu.Unlock()

	if at.IsZero() {
		delete(m.sampler.lastSample, lbARN)
		return
	}

	m.sampler.lastSample[lbARN] = at
}

// lbMetricsNamespace returns the CloudWatch namespace and metric catalog for
// a load balancer type, or "" for a type that publishes none.
func lbMetricsNamespace(lbType string) (string, []lbMetric) {
	switch lbType {
	case lbTypeApplication, "":
		return namespaceALB, albMetrics
	case lbTypeNetwork:
		return namespaceNLB, nlbMetrics
	default:
		return "", nil
	}
}

// arnSuffix returns the part of an ELBv2 ARN from marker on, keeping the
// marker when keep is set; it is the value CloudWatch uses for the LoadBalancer
// ("app/my-lb/50dc...") and TargetGroup ("targetgroup/my-tg/73e2...") dimensions.
func arnSuffix(arn, marker string, keep bool) string {
	i := strings.Index(arn, marker)
	if i < 0 {
		return arn
	}

	if keep {
		return arn[i:]
	}

	return arn[i+len(marker):]
}

// lbTypeSegment is the type component of a load balancer ARN.
func lbTypeSegment(lbType string) string {
	switch lbType {
	case lbTypeNetwork:
		return "net"
	case lbTypeGateway:
		return "gwy"
	default:
		return "app"
	}
}

// targetCounts is the number of healthy and unhealthy targets in a target group.
type targetCounts struct{ healthy, unhealthy int }

// countTargets tallies a target group's targets by observed health. A target
// still initial, draining or unused is neither healthy nor unhealthy.
func (m *Mock) countTargets(ctx context.Context, tgARN string) targetCounts {
	var c targetCounts

	health, err := m.DescribeTargetHealth(ctx, tgARN)
	if err != nil {
		return c
	}

	for i := range health {
		switch health[i].State {
		case targetStateHealthy:
			c.healthy++
		case targetStateUnhealthy:
			c.unhealthy++
		}
	}

	return c
}

// lbTargetGroups lists the target groups a load balancer's listeners forward to
// (default actions and rules), in a stable order.
func (m *Mock) lbTargetGroups(lbARN string) []string {
	var arns []string

	seen := make(map[string]struct{})

	add := func(actions []driver.RuleAction) {
		for i := range actions {
			for _, tg := range actionTargetGroups(&actions[i]) {
				if _, dup := seen[tg]; !dup {
					seen[tg] = struct{}{}

					arns = append(arns, tg)
				}
			}
		}
	}

	rules := m.rules.SortedValues()

	listeners := m.listeners.SortedValues()

	for li := range listeners {
		l := &listeners[li]
		if l.LBARN != lbARN {
			continue
		}

		add(l.DefaultActions)

		for i := range rules {
			if rules[i].ListenerARN == l.ARN {
				add(rules[i].Actions)
			}
		}
	}

	return arns
}

// lbSample builds the datums of one sample of lb at each timestamp. counts maps
// a target group ARN to its host counts.
func lbSample(lb *driver.LBInfo, counts map[string]targetCounts, stamps []time.Time) []mondriver.MetricDatum {
	ns, catalog := lbMetricsNamespace(lb.Type)
	if ns == "" {
		return nil
	}

	lbDim := arnSuffix(lb.ARN, "loadbalancer/", false)

	dimSets := []map[string]string{{dimLoadBalancer: lbDim}}
	for _, az := range lbZones(lb) {
		dimSets = append(dimSets, map[string]string{dimLoadBalancer: lbDim, dimZone: az})
	}

	var data []mondriver.MetricDatum

	for _, ts := range stamps {
		for _, metric := range catalog {
			for _, dims := range dimSets {
				data = append(data, mondriver.MetricDatum{
					Namespace: ns, MetricName: metric.name, Unit: metric.unit,
					Dimensions: dims, Timestamp: ts,
				})
			}
		}

		for tgARN, c := range counts {
			dims := map[string]string{dimTargetGroup: arnSuffix(tgARN, "targetgroup/", true), dimLoadBalancer: lbDim}
			data = append(data,
				mondriver.MetricDatum{
					Namespace: ns, MetricName: metricHealthyHosts, Value: float64(c.healthy), Unit: unitCount,
					Dimensions: dims, Timestamp: ts,
				},
				mondriver.MetricDatum{
					Namespace: ns, MetricName: metricUnhealthyHosts, Value: float64(c.unhealthy), Unit: unitCount,
					Dimensions: dims, Timestamp: ts,
				})
		}
	}

	return data
}

// lbZones returns the distinct availability zones of lb's subnets, in subnet order.
func lbZones(lb *driver.LBInfo) []string {
	var zones []string

	seen := make(map[string]struct{})

	for _, subnet := range lb.Subnets {
		az := lb.SubnetAZs[subnet]
		if az == "" {
			continue
		}

		if _, dup := seen[az]; !dup {
			seen[az] = struct{}{}

			zones = append(zones, az)
		}
	}

	return zones
}

// currentCounts reads the host counts of every target group lb forwards to.
func (m *Mock) currentCounts(ctx context.Context, lbARN string) map[string]targetCounts {
	counts := make(map[string]targetCounts)

	for _, tg := range m.lbTargetGroups(lbARN) {
		if _, ok := m.tgs.Get(tg); ok {
			counts[tg] = m.countTargets(ctx, tg)
		}
	}

	return counts
}

// backfillStamps returns n one-minute timestamps ending at end, oldest first.
func backfillStamps(end time.Time, n int) []time.Time {
	stamps := make([]time.Time, n)
	for i := range stamps {
		stamps[i] = end.Add(-time.Duration(n-1-i) * time.Minute)
	}

	return stamps
}

// publish sends data to the monitoring backend. It must be called without any
// ELB lock held: a CloudWatch alarm action can notify an SNS topic that calls
// back into other services.
func (m *Mock) publish(ctx context.Context, data []mondriver.MetricDatum) {
	mon := m.monitoringBackend()
	if mon == nil || len(data) == 0 {
		return
	}

	_ = mon.PutMetricData(ctx, data)
}

// emitLBCreated publishes the backfilled initial samples of a new load balancer.
func (m *Mock) emitLBCreated(ctx context.Context, lb *driver.LBInfo, now time.Time) {
	if m.monitoringBackend() == nil {
		return
	}

	m.publish(ctx, lbSample(lb, nil, backfillStamps(now, backfillPoints)))
	m.markSampled(lb.ARN, now)
}

// emitLBDeleted publishes zeros for a deleted load balancer and its target groups.
func (m *Mock) emitLBDeleted(ctx context.Context, lb *driver.LBInfo, tgs []string, now time.Time) {
	if m.monitoringBackend() == nil {
		return
	}

	counts := make(map[string]targetCounts, len(tgs))
	for _, tg := range tgs {
		counts[tg] = targetCounts{}
	}

	m.publish(ctx, lbSample(lb, counts, []time.Time{now}))
	m.markSampled(lb.ARN, time.Time{})
}

// emitLB publishes one current sample of the load balancer with the given ARN.
func (m *Mock) emitLB(ctx context.Context, lbARN string) {
	if m.monitoringBackend() == nil {
		return
	}

	lb, ok := m.lbs.Get(lbARN)
	if !ok {
		return
	}

	now := m.opts.Clock.Now()

	m.publish(ctx, lbSample(&lb, m.currentCounts(ctx, lbARN), []time.Time{now}))
	m.markSampled(lbARN, now)
}

// emitTargetGroupLBs publishes a fresh sample for every load balancer that
// forwards to the target group, so alarms on its host counts see a change when
// targets register or deregister.
func (m *Mock) emitTargetGroupLBs(ctx context.Context, tgARN string) {
	if m.monitoringBackend() == nil {
		return
	}

	lbs := m.lbs.SortedValues()

	for i := range lbs {
		lb := &lbs[i]

		for _, tg := range m.lbTargetGroups(lb.ARN) {
			if tg == tgARN {
				m.emitLB(ctx, lb.ARN)
				break
			}
		}
	}
}

// Tick publishes a sample for every load balancer whose last sample is at least
// sampleInterval old at now, and reports whether it published anything. It has
// the config.Tickable signature of the shared serve scheduler; library mode never
// calls it, so tests drive it with a FakeClock.
func (m *Mock) Tick(_ context.Context, now time.Time) bool {
	if m.monitoringBackend() == nil {
		return false
	}

	ctx := context.Background()
	published := false

	lbs := m.lbs.SortedValues()

	for i := range lbs {
		lb := &lbs[i]

		m.sampler.mu.Lock()
		last, seen := m.sampler.lastSample[lb.ARN]
		m.sampler.mu.Unlock()

		if seen && now.Sub(last) < sampleInterval {
			continue
		}

		data := lbSample(lb, m.currentCounts(ctx, lb.ARN), []time.Time{now})
		m.markSampled(lb.ARN, now)

		if len(data) > 0 {
			m.publish(ctx, data)

			published = true
		}
	}

	return published
}
