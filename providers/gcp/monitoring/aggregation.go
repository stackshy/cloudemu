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
			if series, err = reduceSeries(series, red, agg.GroupByFields); err != nil {
				return nil, err
			}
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

// alignerRule is the metric kinds and value types an aligner accepts.
type alignerRule struct {
	kinds []string
	types []string
}

func alignerRules() map[string]alignerRule {
	gauge := []string{kindGauge}
	gaugeDelta := []string{kindGauge, kindDelta}
	counters := []string{kindDelta, kindCumulative}
	numeric := []string{typeDouble, typeInt64}
	boolean := []string{typeBool}
	dist := []string{typeDistribution}
	summable := []string{typeDouble, typeInt64, typeDistribution}

	return map[string]alignerRule{
		fnDelta: {counters, summable}, fnRate: {counters, numeric},
		fnMin: {gaugeDelta, numeric}, fnMax: {gaugeDelta, numeric}, fnMean: {gaugeDelta, numeric},
		fnStddev: {gaugeDelta, numeric}, fnSum: {gaugeDelta, summable},
		fnCount: {gaugeDelta, []string{typeDouble, typeInt64, typeBool}},
		fnTrue:  {gauge, boolean}, fnFalse: {gauge, boolean}, fnFraction: {gauge, boolean},
		fnOlder: {gauge, []string{typeDouble, typeInt64, typeBool, typeString, typeDistribution}},
		fnP99:   {gaugeDelta, dist}, fnP95: {gaugeDelta, dist}, fnP50: {gaugeDelta, dist}, fnP05: {gaugeDelta, dist},
	}
}

func checkAligner(al string, s *driver.GCPTimeSeries) error {
	rule := alignerRules()[al]
	if slices.Contains(rule.kinds, s.MetricKind) && slices.Contains(rule.types, s.ValueType) {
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

		if err := alignOne(&s, al, period, start, end); err != nil {
			return nil, err
		}

		if len(s.Points) > 0 {
			out = append(out, s)
		}
	}

	return out, nil
}

// alignOne replaces a series' points with one per window in the interval.
func alignOne(s *driver.GCPTimeSeries, al string, period time.Duration, start, end time.Time) error {
	points := s.Points
	if (al == fnDelta || al == fnRate) && s.MetricKind == kindCumulative {
		points = increments(points)
	}

	buckets := map[int64][]driver.GCPPoint{}

	for _, p := range points {
		k := int64(end.Sub(p.EndTime) / period)
		if t := end.Add(-time.Duration(k) * period); !t.Before(start) {
			buckets[k] = append(buckets[k], p)
		}
	}

	s.MetricKind, s.ValueType, s.Points = alignedKind(al, s.MetricKind), alignedType(al, s.ValueType), nil

	for _, k := range slices.Sorted(maps.Keys(buckets)) {
		t := end.Add(-time.Duration(k) * period)

		p, err := alignedPoint(al, buckets[k], s.ValueType, period)
		if err != nil {
			return err
		}

		p.StartTime, p.EndTime = t, t
		if s.MetricKind == kindDelta {
			p.StartTime = t.Add(-period)
		}

		s.Points = append(s.Points, p)
	}

	return nil
}

// increments turns cumulative points, newest first, into the growth since the
// point before each. The oldest point has no predecessor and is only the
// baseline. A new start time or a falling value is a counter reset, after which
// the whole value is new.
func increments(points []driver.GCPPoint) []driver.GCPPoint {
	var out []driver.GCPPoint

	for i := 0; i+1 < len(points); i++ {
		cur, prev := points[i], points[i+1]
		if cur.StartTime.Equal(prev.StartTime) {
			cur.Value = valueSince(cur.Value, prev.Value)
		}

		out = append(out, cur)
	}

	return out
}

// valueSince is cur minus prev, or cur when the counter was reset.
func valueSince(cur, prev driver.GCPValue) driver.GCPValue {
	switch {
	case cur.Distribution != nil:
		return driver.GCPValue{Distribution: distributionSince(cur.Distribution, prev.Distribution)}
	case numberOf(&cur) < numberOf(&prev):
		return cur
	case cur.Int64 != nil:
		return typedNumber(numberOf(&cur)-numberOf(&prev), typeInt64)
	default:
		return typedNumber(numberOf(&cur)-numberOf(&prev), typeDouble)
	}
}

func alignedKind(al, in string) string {
	switch {
	case al == fnDelta, al == fnSum && in == kindDelta:
		return kindDelta
	case al == fnOlder:
		return in
	default:
		return kindGauge
	}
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
func alignedPoint(fn string, pts []driver.GCPPoint, valueType string, period time.Duration) (driver.GCPPoint, error) {
	if fn == fnOlder {
		return driver.GCPPoint{Value: pts[0].Value}, nil
	}

	values := make([]driver.GCPValue, len(pts))
	for i := range pts {
		values[i] = pts[i].Value
	}

	switch fn {
	case fnDelta:
		fn = fnSum
	case fnRate:
		v := typedNumber(sumValues(numbersOf(values))/period.Seconds(), valueType)

		return driver.GCPPoint{Value: v}, nil
	}

	v, err := combineValues(fn, values, valueType)

	return driver.GCPPoint{Value: v}, err
}

func numbersOf(values []driver.GCPValue) []float64 {
	out := make([]float64, len(values))
	for i := range values {
		out[i] = numberOf(&values[i])
	}

	return out
}

// combineValues applies an aligner or reducer to numbers or distributions.
func combineValues(fn string, values []driver.GCPValue, valueType string) (driver.GCPValue, error) {
	if values[0].Distribution != nil {
		return combineDistributions(fn, values)
	}

	return typedNumber(combine(fn, numbersOf(values)), valueType), nil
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
		rank, _ := percentileRank(fn)

		return percentile(values, rank)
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

// window is the interval of an aligned point. Its start and end are equal unless
// the series is DELTA.
type window struct {
	start, end time.Time
}

// reduceSeries combines aligned series that share the group-by values. The
// reduced points keep the alignment windows.
func reduceSeries(series []driver.GCPTimeSeries, fn string, groupBy []string) ([]driver.GCPTimeSeries, error) {
	groups := map[string]*driver.GCPTimeSeries{}
	values := map[string]map[window][]driver.GCPValue{}

	for i := range series {
		g := groupOf(&series[i], fn, groupBy)
		id := (&seriesID{
			metricType: g.MetricType, metricLabels: g.MetricLabels,
			resourceType: g.ResourceType, resourceLabels: g.ResourceLabels,
		}).key()

		if groups[id] == nil {
			groups[id], values[id] = g, map[window][]driver.GCPValue{}
		}

		for _, p := range series[i].Points {
			w := window{start: p.StartTime, end: p.EndTime}
			values[id][w] = append(values[id][w], p.Value)
		}
	}

	out := make([]driver.GCPTimeSeries, 0, len(groups))

	for _, id := range slices.Sorted(maps.Keys(groups)) {
		g := groups[id]
		windows := slices.SortedFunc(maps.Keys(values[id]), func(a, b window) int { return b.end.Compare(a.end) })

		for _, w := range windows {
			v, err := combineValues(fn, values[id][w], g.ValueType)
			if err != nil {
				return nil, err
			}

			g.Points = append(g.Points, driver.GCPPoint{StartTime: w.start, EndTime: w.end, Value: v})
		}

		out = append(out, *g)
	}

	return out, nil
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
