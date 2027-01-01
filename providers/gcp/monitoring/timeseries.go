package monitoring

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// minPeriodSeconds is one minute, the shortest alignment period.
const minPeriodSeconds = 60

const statAverage = "Average"

// A series written with timeSeries.create is stored under its whole identity.
// These are the dimension keys for it, next to keyMetricLabels and
// keyResourceLabels. Other series have the dimensions their sender gave them.
const (
	keyProject    = "project"
	keyMetricKind = "metric.kind"
	keyValueType  = "metric.value_type"
)

// PutMetricData stores metric data points and evaluates the alarms on them.
func (m *Mock) PutMetricData(ctx context.Context, data []driver.MetricDatum) error {
	if len(data) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "metric data is required")
	}

	m.storeMetrics(ctx, data, metricstore.OriginAPI)

	return nil
}

// AutoMetrics is the Cloud Monitoring that the other emulated services send
// their metrics to. Such a write cannot add series past the emulator's cap.
type AutoMetrics struct{ *Mock }

// AutoMetrics returns the view of m for the other services.
func (m *Mock) AutoMetrics() AutoMetrics { return AutoMetrics{Mock: m} }

// PutMetricData stores metrics an emulated service sends about itself.
func (a AutoMetrics) PutMetricData(ctx context.Context, data []driver.MetricDatum) error {
	a.storeMetrics(ctx, data, metricstore.OriginInternal)

	return nil
}

// storeMetrics stores datapoints and evaluates the alarms on their metrics. A
// datum without a timestamp is stamped with the time it is received.
func (m *Mock) storeMetrics(ctx context.Context, data []driver.MetricDatum, origin metricstore.Origin) {
	now := m.opts.Clock.Now().UTC()
	updated := map[metricstore.Metric]bool{}

	for i := range data {
		d := data[i]
		if d.Timestamp.IsZero() {
			d.Timestamp = now
		}

		m.metrics.Put(&d, origin)

		updated[metricstore.Metric{Namespace: d.Namespace, Name: d.MetricName}] = true
	}

	m.evaluateMetricAlarms(ctx, updated)
}

// storedDims is the identity of a written series as the dimensions of the store.
func storedDims(s *seriesID) map[string]string {
	dims := map[string]string{
		keyProject: s.project, keyResourceType: s.resourceType, keyMetricKind: s.metricKind, keyValueType: s.valueType,
	}

	for k, v := range s.metricLabels {
		dims[keyMetricLabels+k] = v
	}

	for k, v := range s.resourceLabels {
		dims[keyResourceLabels+k] = v
	}

	return dims
}

// writtenSeries is the inverse of storedDims.
func writtenSeries(mtype string, dims map[string]string) seriesID {
	s := seriesID{
		project: dims[keyProject], metricType: mtype, metricLabels: map[string]string{},
		resourceType: dims[keyResourceType], resourceLabels: map[string]string{},
		metricKind: dims[keyMetricKind], valueType: dims[keyValueType],
	}

	for k, v := range dims {
		if label, ok := strings.CutPrefix(k, keyMetricLabels); ok {
			s.metricLabels[label] = v
		} else if label, ok := strings.CutPrefix(k, keyResourceLabels); ok {
			s.resourceLabels[label] = v
		}
	}

	return s
}

func written(dims map[string]string) bool {
	_, ok := dims[keyResourceType]

	return ok
}

// plainDims are the dimensions a series has in the portable API: the labels of
// a written series, or else what its sender gave it.
func plainDims(dims map[string]string) map[string]string {
	if !written(dims) {
		return dims
	}

	s := writtenSeries("", dims)
	out := s.resourceLabels
	maps.Copy(out, s.metricLabels)

	return out
}

// datums reads the data in [from, to) of every series of a metric whose
// dimensions match, oldest first, limited to a unit unless it is empty.
func (m *Mock) datums(
	namespace, name, unit string, match func(dims map[string]string) bool, from, to time.Time, period int,
) []driver.MetricDatum {
	var out []driver.MetricDatum

	for _, s := range m.metrics.Match(namespace, name, nil) {
		if s.Key.Namespace == namespace && s.Key.Name == name && match(plainDims(s.Dimensions)) {
			out = append(out, m.metrics.Query(s.Key, from, to, time.Duration(periodOrDefault(period))*time.Second)...)
		}
	}

	out = slices.DeleteFunc(out, func(d driver.MetricDatum) bool { return !alarmeval.MatchUnit(d.Unit, unit) })
	slices.SortStableFunc(out, func(a, b driver.MetricDatum) int { return a.Timestamp.Compare(b.Timestamp) })

	return out
}

func periodOrDefault(period int) int { return max(period, minPeriodSeconds) }

// GetMetricData aggregates one metric over the periods of the query. The start
// is rounded down to the resolution the data of that age is kept at.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) GetMetricData(_ context.Context, input driver.GetMetricInput) (*driver.MetricDataResult, error) {
	start := m.metrics.Align(input.Namespace, input.StartTime)
	match := func(dims map[string]string) bool { return alarmeval.MatchDimensions(dims, input.Dimensions) }
	data := m.datums(input.Namespace, input.MetricName, input.Unit, match, start, input.EndTime, input.Period)

	return buildMetricResult(data, start, periodOrDefault(input.Period), input.Stat), nil
}

func buildMetricResult(data []driver.MetricDatum, start time.Time, period int, stat string) *driver.MetricDataResult {
	result := &driver.MetricDataResult{Timestamps: []time.Time{}, Values: []float64{}}
	step := time.Duration(period) * time.Second

	// data is sorted, so the datapoints of a period are next to each other.
	for len(data) > 0 {
		at := start.Add(data[0].Timestamp.Sub(start) / step * step)

		n := slices.IndexFunc(data, func(d driver.MetricDatum) bool { return !d.Timestamp.Before(at.Add(step)) })
		if n < 0 {
			n = len(data)
		}

		if v, ok := alarmeval.StatValue(data[:n], cmp.Or(stat, statAverage)); ok {
			result.Timestamps = append(result.Timestamps, at)
			result.Values = append(result.Values, v)
		}

		data = data[n:]
	}

	return result
}

// ListMetrics returns the names of the metrics with data in a namespace.
func (m *Mock) ListMetrics(_ context.Context, namespace string) ([]string, error) {
	names := []string{}

	// The series come sorted, so equal names are next to each other.
	for _, s := range m.metrics.Match(namespace, "", nil) {
		if s.Key.Namespace == namespace {
			names = append(names, s.Key.Name)
		}
	}

	return slices.Compact(names), nil
}
