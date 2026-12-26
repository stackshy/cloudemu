package cloudwatch

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// SourceMetric is the current value of one metric. It has no timestamp: a
// source keeps no history.
type SourceMetric struct {
	MetricName string
	Value      float64
	Unit       string
	Dimensions map[string]string
}

// MetricSource is a service whose metrics are computed from its state when
// they are read, instead of being put.
type MetricSource interface {
	// Metrics returns the current value of every metric of the source.
	Metrics(ctx context.Context) []SourceMetric
}

// SetMetricSource adds the metrics of source to the namespace. The source is
// never read while a lock of m is held, so it may take its own.
func (m *Mock) SetMetricSource(namespace string, source MetricSource) {
	if m.sources == nil {
		m.sources = map[string]MetricSource{}
	}

	m.sources[namespace] = source
}

// sourced is what the metric sources returned at now, by namespace.
type sourced struct {
	now     time.Time
	metrics map[string][]SourceMetric
	// everyPeriod gives the current value to every period of a range and not
	// only to the last one. A source has no history, and an alarm over
	// several periods could not leave INSUFFICIENT_DATA with one datapoint.
	everyPeriod bool
}

// readSources reads the sources of the namespaces that have one. Callers must
// not hold alarmMu or mu.
func (m *Mock) readSources(ctx context.Context, namespaces ...string) sourced {
	src := sourced{now: m.opts.Clock.Now(), metrics: map[string][]SourceMetric{}}

	for _, ns := range namespaces {
		if s := m.sources[ns]; s != nil && src.metrics[ns] == nil {
			src.metrics[ns] = append([]SourceMetric{}, s.Metrics(ctx)...)
		}
	}

	return src
}

// readAlarmSources reads the sources the alarms watch. Callers must not hold
// alarmMu or mu.
func (m *Mock) readAlarmSources(ctx context.Context, alarms ...*alarmData) sourced {
	var namespaces []string

	if len(m.sources) > 0 {
		for _, a := range alarms {
			for _, metric := range alarmMetrics(a) {
				namespaces = append(namespaces, metric.Namespace)
			}
		}
	}

	src := m.readSources(ctx, namespaces...)
	src.everyPeriod = true

	return src
}

// sourcesRead reports whether src holds every source the alarm watches. An
// alarm put after src was read may watch another one.
func (m *Mock) sourcesRead(src *sourced, a *alarmData) bool {
	if len(m.sources) == 0 {
		return true
	}

	for _, metric := range alarmMetrics(a) {
		if m.sources[metric.Namespace] != nil && src.metrics[metric.Namespace] == nil {
			return false
		}
	}

	return true
}

// identifiers lists the sourced metrics that are not in stored.
func (s *sourced) identifiers(stored []driver.MetricIdentifier) []driver.MetricIdentifier {
	if len(s.metrics) == 0 {
		return nil
	}

	known := make(map[metricstore.SeriesKey]bool, len(stored))
	for i := range stored {
		known[metricstore.KeyOf(stored[i].Namespace, stored[i].MetricName, stored[i].Dimensions)] = true
	}

	var out []driver.MetricIdentifier

	for _, ns := range slices.Sorted(maps.Keys(s.metrics)) {
		for _, d := range s.metrics[ns] {
			if !known[metricstore.KeyOf(ns, d.MetricName, d.Dimensions)] {
				out = append(out, driver.MetricIdentifier{Namespace: ns, MetricName: d.MetricName, Dimensions: copyDims(d.Dimensions)})
			}
		}
	}

	return out
}

// datums returns the sourced data of a metric in [from, to), oldest first. The
// metric is the first one that has at least the given dimensions. A range that
// ended more than a period ago has no data, because the value it had then is
// not known.
func (s *sourced) datums(namespace, name string, dims map[string]string, from, to time.Time, period time.Duration) []driver.MetricDatum {
	i := slices.IndexFunc(s.metrics[namespace], func(d SourceMetric) bool {
		return d.MetricName == name && hasDims(d.Dimensions, dims)
	})
	if i < 0 || to.Before(s.now.Add(-max(period, time.Minute))) {
		return nil
	}

	at := to.Add(-time.Nanosecond)
	if at.After(s.now) {
		at = s.now
	}

	var out []driver.MetricDatum

	d := s.metrics[namespace][i]

	for ; !at.Before(from); at = at.Add(-period) {
		out = append(out, driver.MetricDatum{
			Namespace: namespace, MetricName: d.MetricName, Value: d.Value, Unit: d.Unit, Dimensions: d.Dimensions, Timestamp: at,
		})

		if !s.everyPeriod {
			break
		}
	}

	slices.Reverse(out)

	return out
}

// hasDims reports whether have holds every dimension of want.
func hasDims(have, want map[string]string) bool {
	for k, v := range want {
		if got, ok := have[k]; !ok || got != v {
			return false
		}
	}

	return true
}
