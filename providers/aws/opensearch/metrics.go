package opensearch

import (
	"context"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// AWS/ES CloudWatch metrics
// (https://docs.aws.amazon.com/opensearch-service/latest/developerguide/managedomains-cloudwatchmetrics.html).
// Every metric has the DomainName and ClientId (account ID) dimensions.
//
// Tick publishes the cluster metrics whose values the emulator knows, for each
// Active domain, at the 60 second interval of the real service. The request
// metrics are published as each data-plane request is served. CPU, memory,
// storage, latency and thread-pool metrics describe hosts that do not run here
// and are not published.
const (
	metricsNamespace = "AWS/ES"
	metricsInterval  = time.Minute

	dimDomainName = "DomainName"
	dimClientID   = "ClientId"
	unitCount     = "Count"

	healthGreen  = "green"
	healthYellow = "yellow"
	healthRed    = "red"
)

// SetMonitoring wires the CloudWatch backend that receives the AWS/ES metrics.
// Without one nothing is published.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) datum(domain, metric string, value float64, at time.Time) mondriver.MetricDatum {
	return mondriver.MetricDatum{
		Namespace: metricsNamespace, MetricName: metric, Value: value, Unit: unitCount, Timestamp: at,
		Dimensions: map[string]string{dimDomainName: domain, dimClientID: m.opts.AccountID},
	}
}

// Tick is the OpenSearch work of the shared serve scheduler (config.Tickable):
// it removes the domains whose Deleting window has ended at now and publishes
// the cluster metrics that are due. It reports whether it did either.
func (m *Mock) Tick(ctx context.Context, now time.Time) bool {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	names := m.domains.Keys()
	sort.Strings(names)

	reaped := false

	var data []mondriver.MetricDatum

	for _, name := range names {
		if m.reapIfGone(name, now) {
			reaped = true

			continue
		}

		if dd, ok := m.domains.Get(name); ok && m.monitoring != nil {
			data = append(data, m.dueMetrics(dd, now)...)
		}
	}

	if len(data) > 0 {
		_ = m.monitoring.PutMetricData(ctx, data)
	}

	return reaped || len(data) > 0
}

// sampleDue reports whether the metrics of a domain are due at now. Only an
// Active domain has any.
func sampleDue(dd *domainData, now time.Time) bool {
	return domainStateAt(dd, now) == driver.ProcessingActive &&
		(dd.metricsSampleAt.IsZero() || now.Sub(dd.metricsSampleAt) >= metricsInterval)
}

// dueMetrics samples a domain's cluster metrics when they are due, and records
// the sample time. It reads the cluster after the edit, because that waits for
// a running write.
func (m *Mock) dueMetrics(dd *domainData, now time.Time) []mondriver.MetricDatum {
	if !sampleDue(dd, now) {
		return nil
	}

	err := m.editDomain(dd, func(cur *domainData) error {
		cur.metricsSampleAt = now
		dd = cur

		return nil
	})
	if err != nil {
		return nil
	}

	c, err := m.clusterOf(dd)
	if err != nil {
		return nil
	}

	h, err := c.Health("")
	if err != nil {
		return nil
	}

	name, warm := dd.status.DomainName, warmNodes(&dd.status.ClusterConfig)

	is := func(status string) float64 {
		if h.Status == status {
			return 1
		}

		return 0
	}

	values := []struct {
		metric string
		value  float64
	}{
		{"ClusterStatus.green", is(healthGreen)},
		{"ClusterStatus.yellow", is(healthYellow)},
		{"ClusterStatus.red", is(healthRed)},
		{"Shards.active", float64(h.ActiveShards)},
		{"Shards.activePrimary", float64(h.ActivePrimaryShards)},
		{"Shards.unassigned", float64(h.UnassignedShards)},
		{"Shards.delayedUnassigned", float64(h.DelayedUnassigned)},
		{"Shards.initializing", float64(h.InitializingShards)},
		{"Shards.relocating", float64(h.RelocatingShards)},
		{"Nodes", float64(h.Nodes + warm)},
		{"SearchableDocuments", float64(c.Stats().Documents)},
		{"ClusterIndexWritesBlocked", 0},
	}

	out := make([]mondriver.MetricDatum, 0, len(values))
	for _, v := range values {
		out = append(out, m.datum(name, v.metric, v.value, now))
	}

	return out
}

// RecordRequest publishes the request metrics of one data-plane request.
func (m *Mock) RecordRequest(ctx context.Context, domainName string, status int) {
	if m.monitoring == nil {
		return
	}

	const classSize = 100

	class := ""

	switch status / classSize {
	case 2: //nolint:mnd // the HTTP status class
		class = "2xx"
	case 3: //nolint:mnd // the HTTP status class
		class = "3xx"
	case 4: //nolint:mnd // the HTTP status class
		class = "4xx"
	default:
		class = "5xx"
	}

	now := m.now()

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		m.datum(domainName, "OpenSearchRequests", 1, now),
		m.datum(domainName, class, 1, now),
	})
}
