package cloudwatch

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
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

var _ driver.MetricStatisticsReader = (*Mock)(nil)

const (
	statSum         = "Sum"
	statMinimum     = "Minimum"
	statMaximum     = "Maximum"
	statSampleCount = "SampleCount"
)

// maxExtendedStatistics is the most ExtendedStatistics one request may ask for.
const maxExtendedStatistics = 10

// validateStatistics applies the GetMetricStatistics rule: "you must specify
// either Statistics or ExtendedStatistics, but not both". ExtendedStatistics
// holds percentiles from p0.0 to p100 only.
func validateStatistics(in *driver.MetricStatisticsInput) error {
	switch {
	case len(in.Statistics) > 0 && len(in.ExtendedStatistics) > 0:
		return refuse(reasonParameterCombination,
			"Must specify either Statistics or ExtendedStatistics, but not both.")
	case len(in.Statistics) == 0 && len(in.ExtendedStatistics) == 0:
		return refuse(reasonMissingParameter, "Must specify either Statistics or ExtendedStatistics.")
	case len(in.ExtendedStatistics) > maxExtendedStatistics:
		return refuse(reasonParameterValue, "The collection ExtendedStatistics must not have more than "+
			strconv.Itoa(maxExtendedStatistics)+" members.")
	}

	for _, s := range in.ExtendedStatistics {
		if !alarmeval.IsPercentile(s) {
			return refuse(reasonParameterValue, "The value "+s+
				" for parameter ExtendedStatistics is not supported. Specify a percentile between p0.0 and p100.")
		}
	}

	return nil
}

// requestedStat is one statistic a GetMetricStatistics request asks for.
type requestedStat struct {
	name     string
	extended bool
}

func requestedStats(in *driver.MetricStatisticsInput) []requestedStat {
	out := make([]requestedStat, 0, len(in.Statistics)+len(in.ExtendedStatistics))

	for _, s := range in.Statistics {
		out = append(out, requestedStat{name: s})
	}

	for _, s := range in.ExtendedStatistics {
		out = append(out, requestedStat{name: s, extended: true})
	}

	return out
}

// GetMetricStatistics reads every requested statistic of a metric. AWS keeps
// data put with different units apart, so an empty Unit gives one datapoint per
// unit.
func (m *Mock) GetMetricStatistics(ctx context.Context, in *driver.MetricStatisticsInput) ([]driver.MetricStatistics, error) {
	if err := validateStatistics(in); err != nil {
		return nil, err
	}

	// Period is required, so zero is out of range here.
	if err := m.ValidatePeriod("Period", in.Period); err != nil {
		return nil, err
	}

	q := driver.GetMetricInput{
		Namespace: in.Namespace, MetricName: in.MetricName, Dimensions: in.Dimensions,
		StartTime: in.StartTime, EndTime: in.EndTime, Period: in.Period, Unit: in.Unit,
	}

	units := []string{in.Unit}
	if in.Unit == "" {
		units = m.MetricUnits(ctx, &q)
	}

	acc := newDatapointAcc()

	for _, unit := range units {
		q.Unit = unit

		for _, stat := range requestedStats(in) {
			q.Stat = stat.name

			res, err := m.GetMetricData(ctx, q)
			if err != nil {
				return nil, err
			}

			acc.add(res, stat, unit)
		}
	}

	return acc.datapoints(), nil
}

// datapointKey is one datapoint slot. Data with different units at the same
// timestamp are separate datapoints.
type datapointKey struct {
	ts   int64
	unit string
}

// datapointAcc merges one result per statistic into one datapoint per
// timestamp and unit, so each datapoint carries every requested statistic.
type datapointAcc struct {
	byKey map[datapointKey]*driver.MetricStatistics
	order []datapointKey
}

func newDatapointAcc() *datapointAcc {
	return &datapointAcc{byKey: map[datapointKey]*driver.MetricStatistics{}}
}

// add merges one statistic's result of the data with unit.
func (a *datapointAcc) add(res *driver.MetricDataResult, stat requestedStat, unit string) {
	for i := range res.Timestamps {
		ts := res.Timestamps[i].UTC()
		key := datapointKey{ts: ts.UnixNano(), unit: unit}

		dp, ok := a.byKey[key]
		if !ok {
			dp = &driver.MetricStatistics{Timestamp: ts, Unit: unit}
			a.byKey[key] = dp
			a.order = append(a.order, key)
		}

		setStat(dp, stat, res.Values[i])
	}
}

// datapoints returns the merged datapoints oldest first, then by unit.
func (a *datapointAcc) datapoints() []driver.MetricStatistics {
	sort.Slice(a.order, func(i, j int) bool {
		if a.order[i].ts != a.order[j].ts {
			return a.order[i].ts < a.order[j].ts
		}

		return a.order[i].unit < a.order[j].unit
	})

	out := make([]driver.MetricStatistics, 0, len(a.order))
	for _, key := range a.order {
		out = append(out, *a.byKey[key])
	}

	return out
}

func setStat(dp *driver.MetricStatistics, stat requestedStat, value float64) {
	v := value

	if stat.extended {
		if dp.ExtendedStatistics == nil {
			dp.ExtendedStatistics = map[string]float64{}
		}

		dp.ExtendedStatistics[stat.name] = v

		return
	}

	switch stat.name {
	case statSum:
		dp.Sum = &v
	case statMinimum:
		dp.Minimum = &v
	case statMaximum:
		dp.Maximum = &v
	case statSampleCount:
		dp.SampleCount = &v
	default:
		dp.Average = &v
	}
}

// ListMetrics visibility windows from API_ListMetrics. A metric that has not
// had data for two weeks is not listed, nor found by SEARCH.
// RecentlyActive=PT3H, its only valid value, narrows that to three hours.
const (
	recentlyActivePT3H = "PT3H"
	recentlyActiveSpan = 3 * time.Hour
	listMetricsSpan    = 14 * 24 * time.Hour
)

// ListRecentMetrics lists the metrics that had data within the window that
// recentlyActive names.
//
//cloudemu:name ListMetricsActive
func (m *Mock) ListRecentMetrics(ctx context.Context, recentlyActive string) ([]driver.MetricIdentifier, error) {
	switch recentlyActive {
	case "":
		return m.ListMetricsActive(ctx, listMetricsSpan)
	case recentlyActivePT3H:
		return m.ListMetricsActive(ctx, recentlyActiveSpan)
	default:
		return nil, refuse(reasonParameterValue, "The parameter RecentlyActive must be a value in the set [PT3H].")
	}
}
