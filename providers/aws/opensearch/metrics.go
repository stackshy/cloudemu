package opensearch

import (
	"context"
	"sort"
	"time"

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
func (m *Mock) Tick(now time.Time) bool {
	names := m.domains.Keys()
	sort.Strings(names)

	reaped := false

	var data []mondriver.MetricDatum

	for _, name := range names {
		dd, ok := m.domains.Get(name)
		if !ok {
			continue
		}

		if m.reapIfGone(name, dd, now) {
			reaped = true

			continue
		}

		if m.monitoring != nil {
			data = append(data, m.dueMetrics(name, dd, now)...)
		}
	}

	if len(data) > 0 {
		_ = m.monitoring.PutMetricData(context.Background(), data)
	}

	return reaped || len(data) > 0
}

// claimSample reports whether an Active domain's metrics are due, and marks
// them taken.
func (m *Mock) claimSample(dd *domainData, now time.Time) (warm int, due bool) {
	dd.mu.Lock()
	defer dd.mu.Unlock()

	if domainStateAt(dd, now) != driver.ProcessingActive ||
		(!dd.metricsSampleAt.IsZero() && now.Sub(dd.metricsSampleAt) < metricsInterval) {
		return 0, false
	}

	dd.metricsSampleAt = now
	dd.cluster.SetProfile(m.profileLocked(dd))

	return warmNodes(&dd.status.ClusterConfig), true
}

// dueMetrics samples an Active domain's cluster metrics when they are due. It
// reads the cluster without dd.mu, because that waits for a running write.
func (m *Mock) dueMetrics(name string, dd *domainData, now time.Time) []mondriver.MetricDatum {
	warm, due := m.claimSample(dd, now)
	if !due {
		return nil
	}

	h, err := dd.cluster.Health("")
	if err != nil {
		return nil
	}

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
		{"SearchableDocuments", float64(dd.cluster.Stats().Documents)},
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
