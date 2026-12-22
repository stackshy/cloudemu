package monitoring

import (
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	alignNone    = "ALIGN_NONE"
	reduceNone   = "REDUCE_NONE"
	alignPrefix  = "ALIGN_"
	reducePrefix = "REDUCE_"

	fnDelta    = "DELTA"
	fnRate     = "RATE"
	fnMin      = "MIN"
	fnMax      = "MAX"
	fnMean     = "MEAN"
	fnCount    = "COUNT"
	fnSum      = "SUM"
	fnStddev   = "STDDEV"
	fnTrue     = "COUNT_TRUE"
	fnFalse    = "COUNT_FALSE"
	fnFraction = "FRACTION_TRUE"
	fnOlder    = "NEXT_OLDER"
	fnP99      = "PERCENTILE_99"
	fnP95      = "PERCENTILE_95"
	fnP50      = "PERCENTILE_50"
	fnP05      = "PERCENTILE_05"
)

func aligners() []string {
	return []string{fnDelta, fnRate, fnMin, fnMax, fnMean, fnCount, fnSum, fnStddev, fnTrue, fnFalse, fnFraction,
		fnOlder, fnP99, fnP95, fnP50, fnP05}
}

func reducers() []string {
	return []string{fnMin, fnMax, fnMean, fnCount, fnSum, fnStddev, fnTrue, fnFalse, fnFraction, fnP99, fnP95, fnP50, fnP05}
}

// aggregate applies the primary and secondary aggregations of a query.
func aggregate(series []driver.GCPTimeSeries, q *driver.GCPTimeSeriesQuery, start time.Time) ([]driver.GCPTimeSeries, error) {
	for _, agg := range []*driver.GCPAggregation{q.Aggregation, q.Secondary} {
		if agg == nil {
			continue
		}

		al, red, err := checkAggregation(agg)
		if err != nil {
			return nil, err
		}

		if al == "" {
			continue
		}

		if series, err = alignSeries(series, al, agg.AlignmentPeriod, start, q.EndTime); err != nil {
			return nil, err
		}

		if red != "" {
			series = reduceSeries(series, red, agg.GroupByFields)
		}
	}

	return series, nil
}

// checkAggregation validates agg and returns the aligner and reducer without
// their enum prefixes, empty when unset.
func checkAggregation(agg *driver.GCPAggregation) (aligner, reducer string, err error) {
	aligner, err = checkPerSeries(agg)
	if err != nil {
		return "", "", err
	}

	red := agg.CrossSeriesReducer
	if red == "" || red == reduceNone {
		return aligner, "", nil
	}

	reducer = strings.TrimPrefix(red, reducePrefix)
	if !strings.HasPrefix(red, reducePrefix) || !slices.Contains(reducers(), reducer) {
		return "", "", invalidField("aggregation.cross_series_reducer", "unsupported reducer %q.", red)
	}

	if aligner == "" {
		return "", "", invalidField("aggregation.per_series_aligner", "a reducer needs an aligner other than ALIGN_NONE.")
	}

	return aligner, reducer, nil
}

func checkPerSeries(agg *driver.GCPAggregation) (string, error) {
	al := agg.PerSeriesAligner
	if al == "" || al == alignNone {
		return "", nil
	}

	aligner := strings.TrimPrefix(al, alignPrefix)
	if !strings.HasPrefix(al, alignPrefix) || !slices.Contains(aligners(), aligner) {
		return "", invalidField("aggregation.per_series_aligner", "unsupported aligner %q.", al)
	}

	if agg.AlignmentPeriod < minAlignment {
		return "", invalidField("aggregation.alignment_period", "must be at least 60 seconds.")
	}

	return aligner, nil
}

func checkAligner(al string, s *driver.GCPTimeSeries) error {
	numeric := s.ValueType == typeDouble || s.ValueType == typeInt64
	ok := true

	switch al {
	case fnDelta, fnRate:
		ok = numeric && s.MetricKind != kindGauge
	case fnTrue, fnFalse, fnFraction:
		ok = s.ValueType == typeBool
	case fnCount, fnOlder:
	default:
		ok = numeric
	}

	if ok {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"The aligner %s%s cannot be applied to metrics with kind %s and value type %s.",
		alignPrefix, al, s.MetricKind, s.ValueType)
}

// alignSeries buckets each series into windows that end at end and step back
// one period at a time.
func alignSeries(
	series []driver.GCPTimeSeries, al string, period time.Duration, start, end time.Time,
) ([]driver.GCPTimeSeries, error) {
	out := make([]driver.GCPTimeSeries, 0, len(series))

	for i := range series {
		s := series[i]
		if err := checkAligner(al, &s); err != nil {
			return nil, err
		}

		buckets := map[int64][]driver.GCPPoint{}

		for _, p := range s.Points {
			k := int64(end.Sub(p.EndTime) / period)
			if t := end.Add(-time.Duration(k) * period); !t.Before(start) {
				buckets[k] = append(buckets[k], p)
			}
		}

		s.ValueType = alignedType(al, s.ValueType)
		s.Points = nil

		if al == fnRate || al == fnDelta {
			s.MetricKind = map[string]string{fnRate: kindGauge, fnDelta: kindDelta}[al]
		} else if al != fnOlder {
			s.MetricKind = kindGauge
		}

		for _, k := range slices.Sorted(maps.Keys(buckets)) {
			t := end.Add(-time.Duration(k) * period)
			s.Points = append(s.Points, alignedPoint(al, buckets[k], s.ValueType, s.MetricKind, t, period))
		}

		if len(s.Points) > 0 {
			out = append(out, s)
		}
	}

	return out, nil
}

func alignedType(fn, in string) string {
	switch fn {
	case fnCount, fnTrue, fnFalse:
		return typeInt64
	case fnMin, fnMax, fnSum, fnOlder, fnDelta:
		return in
	default:
		return typeDouble
	}
}

// alignedPoint combines one window's points, which are newest first.
func alignedPoint(fn string, pts []driver.GCPPoint, valueType, kind string, t time.Time, period time.Duration) driver.GCPPoint {
	out := driver.GCPPoint{StartTime: t, EndTime: t}
	if kind == kindDelta {
		out.StartTime = t.Add(-period)
	}

	if fn == fnOlder {
		out.Value = pts[0].Value

		return out
	}

	values := make([]float64, len(pts))
	for i := range pts {
		values[i] = numberOf(&pts[i].Value)
	}

	var v float64

	switch fn {
	case fnDelta, fnRate:
		v = increase(pts, values)
		if fn == fnRate {
			v /= period.Seconds()
		}
	default:
		v = combine(fn, values)
	}

	out.Value = typedNumber(v, valueType)

	return out
}

// increase is the growth over a window. Cumulative points share a start time and
// grow, so the newest minus the oldest. Delta points add up.
func increase(pts []driver.GCPPoint, values []float64) float64 {
	last := len(pts) - 1
	if len(pts) > 1 && pts[0].StartTime.Equal(pts[last].StartTime) {
		return values[0] - values[last]
	}

	return sumValues(values)
}

func combine(fn string, values []float64) float64 {
	n := float64(len(values))

	switch fn {
	case fnSum, fnTrue:
		return sumValues(values)
	case fnMin:
		return minValue(values)
	case fnMax:
		return maxValue(values)
	case fnCount:
		return n
	case fnFalse:
		return n - sumValues(values)
	case fnStddev:
		mean, sq := sumValues(values)/n, 0.0
		for _, v := range values {
			sq += (v - mean) * (v - mean)
		}

		return math.Sqrt(sq / n)
	case fnP99, fnP95, fnP50, fnP05:
		return percentile(values, map[string]float64{fnP99: 0.99, fnP95: 0.95, fnP50: 0.5, fnP05: 0.05}[fn])
	default:
		return sumValues(values) / n
	}
}

func percentile(values []float64, p float64) float64 {
	sorted := slices.Sorted(slices.Values(values))
	rank := p * float64(len(sorted)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))

	return sorted[lo] + (sorted[hi]-sorted[lo])*(rank-float64(lo))
}

func numberOf(v *driver.GCPValue) float64 {
	switch {
	case v.Double != nil:
		return *v.Double
	case v.Int64 != nil:
		return float64(*v.Int64)
	case v.Bool != nil && *v.Bool:
		return 1
	default:
		return 0
	}
}

func typedNumber(v float64, valueType string) driver.GCPValue {
	switch valueType {
	case typeInt64:
		n := int64(math.Round(v))

		return driver.GCPValue{Int64: &n}
	case typeBool:
		b := v != 0

		return driver.GCPValue{Bool: &b}
	default:
		return driver.GCPValue{Double: &v}
	}
}

// reduceSeries combines aligned series that share the group-by values.
func reduceSeries(series []driver.GCPTimeSeries, fn string, groupBy []string) []driver.GCPTimeSeries {
	groups := map[string]*driver.GCPTimeSeries{}
	values := map[string]map[time.Time][]float64{}

	for i := range series {
		g := groupOf(&series[i], fn, groupBy)
		id := (&seriesID{
			metricType: g.MetricType, metricLabels: g.MetricLabels,
			resourceType: g.ResourceType, resourceLabels: g.ResourceLabels,
		}).key()

		if groups[id] == nil {
			groups[id], values[id] = g, map[time.Time][]float64{}
		}

		for _, p := range series[i].Points {
			values[id][p.EndTime] = append(values[id][p.EndTime], numberOf(&p.Value))
		}
	}

	out := make([]driver.GCPTimeSeries, 0, len(groups))

	for _, id := range slices.Sorted(maps.Keys(groups)) {
		g := groups[id]
		times := slices.SortedFunc(maps.Keys(values[id]), func(a, b time.Time) int { return b.Compare(a) })

		for _, t := range times {
			g.Points = append(g.Points, driver.GCPPoint{
				StartTime: t, EndTime: t, Value: typedNumber(combine(fn, values[id][t]), g.ValueType),
			})
		}

		out = append(out, *g)
	}

	return out
}

// groupOf is the reduced series s falls into, keeping only the grouped labels.
func groupOf(s *driver.GCPTimeSeries, fn string, groupBy []string) *driver.GCPTimeSeries {
	g := &driver.GCPTimeSeries{
		MetricType: s.MetricType, MetricLabels: map[string]string{},
		ResourceType: s.ResourceType, ResourceLabels: map[string]string{},
		MetricKind: s.MetricKind, ValueType: alignedType(fn, s.ValueType), Unit: s.Unit,
	}

	if p := s.ResourceLabels[labelProject]; p != "" {
		g.ResourceLabels[labelProject] = p
	}

	for _, f := range groupBy {
		f = canonicalKey(f)

		if k, ok := strings.CutPrefix(f, "metric.labels."); ok && s.MetricLabels[k] != "" {
			g.MetricLabels[k] = s.MetricLabels[k]
		} else if k, ok := strings.CutPrefix(f, "resource.labels."); ok && s.ResourceLabels[k] != "" {
			g.ResourceLabels[k] = s.ResourceLabels[k]
		}
	}

	return g
}
