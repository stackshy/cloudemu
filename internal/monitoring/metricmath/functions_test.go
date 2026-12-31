package metricmath_test

import (
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricmath"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// ser builds a series from (minute, value) pairs.
func ser(pairs ...float64) metricmath.Series {
	s := metricmath.Series{Timestamps: []time.Time{}, Values: []float64{}}
	for i := 0; i+1 < len(pairs); i += 2 {
		s.Timestamps = append(s.Timestamps, base.Add(time.Duration(pairs[i])*time.Minute))
		s.Values = append(s.Values, pairs[i+1])
	}

	return s
}

// lab holds the metrics of one test, keyed by Id. The metric name is the Id.
type lab map[string]metricmath.Series

func (l lab) queries(expr string) []driver.MetricDataQuery {
	ids := make([]string, 0, len(l))
	for id := range l {
		ids = append(ids, id)
	}

	sort.Strings(ids)

	var qs []driver.MetricDataQuery
	for _, id := range ids {
		qs = append(qs, driver.MetricDataQuery{ID: id, MetricStat: stat(id, 60), ReturnData: boolPtr(false)})
	}

	return append(qs, driver.MetricDataQuery{ID: "e", Expression: expr})
}

func (l lab) fetch(ms *driver.MetricStat, _ int) (metricmath.Series, error) {
	return l[ms.MetricName], nil
}

func (l lab) evaluator(expr string) *metricmath.Evaluator {
	return metricmath.New(l.queries(expr), l.fetch)
}

// minutes returns the minute offsets of a series.
func minutes(s metricmath.Series) []float64 {
	out := make([]float64, 0, len(s.Timestamps))
	for _, ts := range s.Timestamps {
		out = append(out, ts.Sub(base).Minutes())
	}

	return out
}

// points renders a series as minute, value pairs.
func points(s metricmath.Series) []float64 {
	out := make([]float64, 0, 2*len(s.Values))
	for i, v := range s.Values {
		out = append(out, s.Timestamps[i].Sub(base).Minutes(), v)
	}

	return out
}

func (l lab) points(t *testing.T, expr string) []float64 {
	t.Helper()

	require.NoError(t, metricmath.Validate(l.queries(expr), metricmath.ValidateOptions{}), expr)

	s, err := l.evaluator(expr).Resolve("e")
	require.NoError(t, err, expr)

	return points(s)
}

// The comparison table of the metric math reference.
func TestComparisonTable(t *testing.T) {
	l := lab{
		"metric1": ser(0, 30, 1, 20, 2, 0, 3, 0),
		"metric2": ser(0, 20, 2, 20),
	}

	assert.Equal(t, []float64{0, 0, 1, 0, 2, 1, 3, 0}, l.points(t, "metric1 < metric2"))
	assert.Equal(t, []float64{0, 1, 1, 0, 2, 0, 3, 0}, l.points(t, "metric1 >= 30"))
	assert.Equal(t, []float64{0, 1, 1, 0, 2, 0, 3, 0}, l.points(t, "metric1 > 15 AND metric2 > 15"))
	assert.Equal(t, []float64{0, 1, 1, 1, 2, 1, 3, 1}, l.points(t, "metric1 > 15 || metric2 > 15 || metric1 == 0 && 1"))
}

// The IF tables of the reference. metric1 is [1,1,0,0,-], metric2 is
// [30,-,0,0,30], metric3 is [0,0,20,-,20], scalar2 is 5 and scalar3 is 5.
func TestIfTables(t *testing.T) {
	l := lab{
		"metric1": ser(0, 1, 1, 1, 2, 0, 3, 0),
		"metric2": ser(0, 30, 2, 0, 3, 0, 4, 30),
		"metric3": ser(0, 0, 1, 0, 2, 20, 4, 20),
		"metric4": ser(0, 1, 1, 1, 2, 0, 3, 0, 4, 1),
	}
	l["metric1"] = ser(0, 1, 1, 1, 2, 0, 3, 0)

	tests := []struct {
		expr string
		want []float64
	}{
		{"IF(metric1, metric2, metric3)", []float64{0, 30, 1, 0, 2, 20, 3, 0}},
		{"IF(metric1, 5, metric3)", []float64{0, 5, 1, 5, 2, 20}},
		{"IF(metric1, metric2, 5)", []float64{0, 30, 1, 0, 2, 5, 3, 5}},
		{"IF(1, metric2, metric3)", []float64{0, 30, 2, 0, 3, 0, 4, 30}},
		{"IF(0, metric2, metric3)", []float64{0, 0, 1, 0, 2, 20, 4, 20}},
		{"IF(0, metric2)", nil},
		{"IF(metric1 > 0, metric2)", []float64{0, 30, 1, 0}},
		{"IF(metric2 < 10, 10, 2)", []float64{2, 10, 3, 10, 0, 2, 4, 2}},
	}

	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			got := l.points(t, tc.expr)

			if tc.want == nil {
				assert.Empty(t, got)
				return
			}

			assert.ElementsMatch(t, pairsOf(tc.want), pairsOf(got))
		})
	}
}

func pairsOf(p []float64) [][2]float64 {
	var out [][2]float64
	for i := 0; i+1 < len(p); i += 2 {
		out = append(out, [2]float64{p[i], p[i+1]})
	}

	return out
}

func TestAggregates(t *testing.T) {
	l := lab{"s1": ser(0, 1, 1, 2, 2, 3), "s2": ser(0, 10, 2, 30)}

	// A single series gives a scalar, used here inside a larger expression.
	assert.Equal(t, []float64{0, 6, 1, 7, 2, 8}, l.points(t, "s1 + SUM(s1) - 1"))
	assert.Equal(t, []float64{0, -1, 1, 0, 2, 1}, l.points(t, "s1 - AVG(s1)"))
	assert.Equal(t, []float64{0, 0, 1, 1, 2, 2}, l.points(t, "s1 - MIN(s1)"))
	assert.Equal(t, []float64{0, -2, 1, -1, 2, 0}, l.points(t, "s1 - MAX(s1)"))

	// An array gives one series, with a missing point counted as 0.
	assert.Equal(t, []float64{0, 11, 1, 2, 2, 33}, l.points(t, "SUM([s1, s2])"))
	assert.Equal(t, []float64{0, 5.5, 1, 1, 2, 16.5}, l.points(t, "AVG([s1, s2])"))
	assert.Equal(t, []float64{0, 1, 1, 0, 2, 3}, l.points(t, "MIN([s1, s2])"))
	assert.Equal(t, []float64{0, 10, 1, 2, 2, 30}, l.points(t, "MAX([s1, s2])"))
	assert.Equal(t, []float64{0, 4.5, 1, 1, 2, 13.5}, l.points(t, "STDDEV([s1, s2])"))
	assert.Equal(t, []float64{0, 2, 1, 1, 2, 2}, l.points(t, "DATAPOINT_COUNT([s1, s2])"))
}

func TestStddevIsPopulation(t *testing.T) {
	l := lab{"s1": ser(0, 1, 1, 2, 2, 3)}

	// The population standard deviation of 1,2,3 is sqrt(2/3).
	ev := l.evaluator("TIME_SERIES(STDDEV(s1))").WithWindow(base, base.Add(time.Minute))
	s, err := ev.ResolveAt("e", 60)
	require.NoError(t, err)
	require.Len(t, s.Values, 1)
	assert.InDelta(t, 0.816496580927726, s.Values[0], 1e-9)
}

func TestSortAndSlice(t *testing.T) {
	l := lab{"a": ser(0, 1, 1, 2, 2, 3), "b": ser(0, 10), "c": ser(0, 4, 1, 4)}

	labels := func(expr string) []float64 {
		items, err := l.evaluator(expr).ResolveAll("e")
		require.NoError(t, err)

		out := make([]float64, 0, len(items))
		for _, it := range items {
			out = append(out, it.Values[0])
		}

		return out
	}

	// First values identify the series: a=1, b=10, c=4. AVG: a=2, b=10, c=4.
	assert.Equal(t, []float64{10, 4, 1}, labels("SORT([a,b,c], AVG, DESC)"))
	assert.Equal(t, []float64{1, 4}, labels("SORT([a,b,c], SUM, ASC, 2)"))
	assert.Equal(t, []float64{10, 4, 1}, labels("SORT([a,b,c], MAX, DESC)"))
	assert.Equal(t, []float64{4, 1}, labels("SLICE(SORT([a,b,c], AVG, DESC), 1, 3)"))
	assert.Equal(t, []float64{4, 1}, labels("SLICE(SORT([a,b,c], AVG, DESC), 1)"))
	assert.Empty(t, labels("SLICE(SORT([a,b,c], AVG, DESC), 0, 0)"))
	assert.Equal(t, []float64{10}, labels("FIRST(SORT([a,b,c], AVG, DESC))"))
	assert.Equal(t, []float64{1}, labels("LAST(SORT([a,b,c], AVG, DESC))"))
	assert.Equal(t, []float64{10, 4, 1}, labels("REMOVE_EMPTY(SORT([a,b,c], AVG, DESC))"))
}

func TestRateDiffAndFriends(t *testing.T) {
	l := lab{"v": ser(0, 10, 1, 40, 2, 100)}

	assert.Equal(t, []float64{1, 0.5, 2, 1}, l.points(t, "RATE(v)"))
	assert.Equal(t, []float64{1, 30, 2, 60}, l.points(t, "DIFF(v)"))
	assert.Equal(t, []float64{1, 60, 2, 60}, l.points(t, "DIFF_TIME(v)"))
	assert.Equal(t, []float64{0, 10, 1, 50, 2, 150}, l.points(t, "RUNNING_SUM(v)"))
	assert.Equal(t, []float64{0, 10, 1, 40, 2, 100}, l.points(t, "ABS(v)"))
	assert.Equal(t, []float64{0, 5, 1, 20, 2, 50}, l.points(t, "v/2"))

	// m1/PERIOD(m1) with a 60 second period.
	assert.Equal(t, []float64{0, 10.0 / 60, 1, 40.0 / 60, 2, 100.0 / 60}, l.points(t, "v/PERIOD(v)"))
	assert.Equal(t, []float64{0, 1, 1, 4, 2, 10}, l.points(t, "v/10"))
}

func TestMathFunctions(t *testing.T) {
	l := lab{"v": ser(0, -1.5, 1, 2.2, 2, 100)}

	assert.Equal(t, []float64{0, 1.5, 1, 2.2, 2, 100}, l.points(t, "ABS(v)"))
	assert.Equal(t, []float64{0, -1, 1, 3, 2, 100}, l.points(t, "CEIL(v)"))
	assert.Equal(t, []float64{0, -2, 1, 2, 2, 100}, l.points(t, "FLOOR(v)"))
	// A point whose logarithm is not defined is dropped.
	assert.InDelta(t, 0.3424226808222063, l.points(t, "LOG10(v)")[1], 1e-12)
	assert.Equal(t, []float64{2, 2}, l.points(t, "LOG10(v)")[2:])
	assert.InDelta(t, 4.605170185988092, l.points(t, "LOG(v)")[3], 1e-12)
	assert.Empty(t, l.points(t, "TIME_SERIES(2^2)"), "no window, no grid")
}

func TestPowerAndUnary(t *testing.T) {
	l := lab{"v": ser(0, 3)}

	assert.Equal(t, []float64{0, 9}, l.points(t, "v^2"))
	assert.Equal(t, []float64{0, 512}, l.points(t, "2^v^2"))
	assert.Equal(t, []float64{0, -4}, l.points(t, "-2^2+0*v"))
	assert.Equal(t, []float64{0, 1.0 / 8}, l.points(t, "2^-v"))
}

func TestDateFunctions(t *testing.T) {
	// base is Tuesday 2026-09-01 12:00:00 UTC.
	l := lab{"v": ser(0, 1, 1, 1)}

	assert.Equal(t, []float64{0, 0, 1, 1}, l.points(t, "MINUTE(v)"))
	assert.Equal(t, []float64{0, 12, 1, 12}, l.points(t, "HOUR(v)"))
	assert.Equal(t, []float64{0, 2, 1, 2}, l.points(t, "DAY(v)"))
	assert.Equal(t, []float64{0, 1, 1, 1}, l.points(t, "DATE(v)"))
	assert.Equal(t, []float64{0, 9, 1, 9}, l.points(t, "MONTH(v)"))
	assert.Equal(t, []float64{0, 2026, 1, 2026}, l.points(t, "YEAR(v)"))
	assert.Equal(t, []float64{0, float64(base.Unix()), 1, float64(base.Add(time.Minute).Unix())}, l.points(t, "EPOCH(v)"))
	assert.Equal(t, []float64{0, 1, 1, 1}, l.points(t, "IF(DAY(v) < 6, v)"))
}

func TestFillModes(t *testing.T) {
	// v has points at minutes 1 and 4 of the window 0..5.
	l := lab{"v": ser(1, 2, 4, 8), "filler": ser(0, 7, 2, 9)}

	eval := func(expr string) []float64 {
		ev := l.evaluator(expr).WithWindow(base, base.Add(6*time.Minute))
		s, err := ev.ResolveAt("e", 60)
		require.NoError(t, err)

		return points(s)
	}

	assert.Equal(t, []float64{0, 0, 1, 2, 2, 0, 3, 0, 4, 8, 5, 0}, eval("FILL(v, 0)"))
	assert.Equal(t, []float64{1, 2, 2, 2, 3, 2, 4, 8, 5, 8}, eval("FILL(v, REPEAT)"))
	assert.Equal(t, []float64{1, 2, 2, 4, 3, 6, 4, 8}, eval("FILL(v, LINEAR)"))
	assert.Equal(t, []float64{0, 7, 1, 2, 2, 9, 4, 8}, eval("FILL(v, filler)"))
	assert.Equal(t, []float64{0, 5, 1, 2, 2, 5, 3, 5, 4, 8, 5, 5}, eval("FILL(v, 5)"))
	assert.Equal(t, []float64{0, 1, 1, 1, 2, 1, 3, 1, 4, 1, 5, 1}, eval("TIME_SERIES(1)"))
}

func TestFillWithoutWindowDoesNotPanic(t *testing.T) {
	l := lab{"v": ser(1, 2, 4, 8)}

	assert.NotPanics(t, func() {
		// No window: the grid spans the series itself.
		assert.Equal(t, []float64{1, 2, 2, 0, 3, 0, 4, 8}, l.points(t, "FILL(v, 0)"))
	})

	empty := lab{"v": ser()}

	assert.NotPanics(t, func() { assert.Empty(t, empty.points(t, "FILL(v, 0)")) })
	assert.NotPanics(t, func() { assert.Empty(t, empty.points(t, "TIME_SERIES(1)")) })
}

func TestFillEmptySeriesFillsWindow(t *testing.T) {
	l := lab{"v": ser()}
	ev := l.evaluator("FILL(v, 3)").WithWindow(base, base.Add(3*time.Minute))

	s, err := ev.ResolveAt("e", 60)
	require.NoError(t, err)
	assert.Equal(t, []float64{0, 3, 1, 3, 2, 3}, points(s))
}

func TestMetricsFunction(t *testing.T) {
	l := lab{
		"errors1":    ser(0, 1),
		"my_errors2": ser(0, 2),
		"m1":         ser(0, 100),
	}

	run := func(expr string) []float64 {
		s, err := l.evaluator(expr).Resolve("e")
		require.NoError(t, err)

		return points(s)
	}

	count := func(expr string) int {
		items, err := l.evaluator(expr).ResolveAll("e")
		require.NoError(t, err)

		return len(items)
	}

	// The Id is matched as a substring, and expressions are never included.
	assert.Equal(t, []float64{0, 3}, run(`SUM(METRICS("errors"))`))
	assert.Equal(t, []float64{0, 103}, run("SUM(METRICS())"))
	assert.Equal(t, 2, count(`METRICS("errors")`))
	assert.Equal(t, 2, count(`METRICS("m")`), "my_errors2 and m1")
	assert.Equal(t, 2, count(`METRICS("e")`), "errors1 and my_errors2, not the expression e")
	assert.Equal(t, 3, count("METRICS()"))
	assert.Equal(t, 0, count(`METRICS("nothing")`))
	assert.Equal(t, 3, count(`[METRICS("errors"), METRICS("m1")]`))
}

func TestMetricsLabels(t *testing.T) {
	l := lab{"a": ser(0, 1), "b": ser(0, 2)}
	qs := l.queries("METRICS()")
	qs[0].Label = "Alpha"

	items, err := metricmath.New(qs, l.fetch).ResolveAll("e")
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, "Alpha", items[0].Label)
	assert.Equal(t, "b", items[1].Label)
}

func TestResolveMultipleSeriesIsAnError(t *testing.T) {
	l := lab{"a": ser(0, 1), "b": ser(0, 2)}

	_, err := l.evaluator("METRICS()").Resolve("e")
	assert.ErrorIs(t, err, metricmath.ErrMultipleSeries)

	// An array of one series is that series.
	s, err := l.evaluator(`METRICS("a")`).Resolve("e")
	require.NoError(t, err)
	assert.Equal(t, []float64{0, 1}, points(s))

	// An unmatched array is empty.
	s, err = l.evaluator(`METRICS("zzz")`).Resolve("e")
	require.NoError(t, err)
	assert.Empty(t, s.Values)
}

func TestSearchFindsMetrics(t *testing.T) {
	ids := []driver.MetricIdentifier{
		{Namespace: "AWS/EC2", MetricName: "CPUUtilization", Dimensions: map[string]string{"InstanceId": "i-1"}},
		{Namespace: "AWS/EC2", MetricName: "CPUUtilization", Dimensions: map[string]string{"InstanceId": "i-2"}},
		{Namespace: "AWS/EC2", MetricName: "NetworkIn", Dimensions: map[string]string{"InstanceId": "i-1"}},
		{Namespace: "AWS/EC2", MetricName: "CPUUtilization", Dimensions: map[string]string{"InstanceType": "t2.micro"}},
		{Namespace: "App/Custom", MetricName: "CustomCount1", Dimensions: map[string]string{"Project2-trial333": "ProjectA"}},
		{Namespace: "App/Custom", MetricName: "Network-Errors-2"},
	}

	tests := []struct {
		name string
		expr string
		want int
	}{
		{"schema and property", `{AWS/EC2,InstanceId} MetricName="CPUUtilization"`, 2},
		{"schema alone", `{AWS/EC2,InstanceId}`, 3},
		{"namespace only schema", `{AWS/EC2}`, 4},
		{"schema is an exact dimension name set", `{AWS/EC2,InstanceId,Other}`, 0},
		{"partial token", `{AWS/EC2,InstanceId} cpu`, 2},
		{"partial is case insensitive", `{AWS/EC2,InstanceId} CPU`, 2},
		{"exact term", `"CPUUtilization"`, 3},
		{"exact needs whole value", `"CPU"`, 0},
		{"exact is case sensitive", `"cpuutilization"`, 0},
		{"implicit AND", `{AWS/EC2,InstanceId} network packets`, 0},
		{"AND", `{AWS/EC2,InstanceId} CPUUtilization AND i-1`, 1},
		{"OR", `{AWS/EC2,InstanceId} MetricName=CPUUtilization OR MetricName=NetworkIn`, 3},
		{"NOT", `{AWS/EC2,InstanceId} MetricName="CPUUtilization" NOT i-1`, 1},
		{"NOT alone", `NOT Namespace=AWS`, 2},
		{"grouping", `(EC2 OR Custom) AND MetricName=NetworkIn`, 1},
		{"dimension property", `InstanceType=micro`, 1},
		{"dimension property exact", `InstanceType="t2.micro" Namespace="AWS/EC2"`, 1},
		{"camel token", `count`, 1},
		{"composite token", `CustomCount`, 1},
		{"composite with digit", `Count1`, 1},
		{"lowercase run is one token", `customcount`, 0},
		{"lowercase run with digit", `count1`, 0},
		{"mixed case that splits wrongly", `couNT`, 0},
		{"non alphanumerics are delimiters", `network/errors`, 1},
		{"digits are tokens", `trial 333`, 1},
		{"lowercase operators are terms", `cpu or network`, 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			qs := []driver.MetricDataQuery{{ID: "e", Expression: "SEARCH('" + tc.expr + "', 'Average', 60)"}}
			qs[0].Expression = `SEARCH("` + escapeDoubleQuotes(tc.expr) + `", 'Average', 60)`

			require.NoError(t, metricmath.Validate(qs, metricmath.ValidateOptions{}))

			ev := metricmath.New(qs, func(*driver.MetricStat, int) (metricmath.Series, error) { return ser(0, 1), nil }).
				WithSearch(func() ([]driver.MetricIdentifier, error) { return ids, nil })

			items, err := ev.ResolveAll("e")
			require.NoError(t, err)
			assert.Len(t, items, tc.want)
		})
	}
}

func escapeDoubleQuotes(s string) string {
	var out []byte

	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			out = append(out, '\\')
		}

		out = append(out, s[i])
	}

	return string(out)
}

func TestSearchStatPeriodAndLabels(t *testing.T) {
	ids := []driver.MetricIdentifier{
		{Namespace: "N", MetricName: "Z", Dimensions: map[string]string{"Host": "b"}},
		{Namespace: "N", MetricName: "A", Dimensions: map[string]string{"Host": "a"}},
	}

	var seen []driver.MetricStat

	qs := []driver.MetricDataQuery{{ID: "e", Expression: `SEARCH('{N,Host}', 'Maximum', 120)`}}
	ev := metricmath.New(qs, func(ms *driver.MetricStat, period int) (metricmath.Series, error) {
		cp := *ms
		cp.Period = period
		seen = append(seen, cp)

		return ser(0, 1), nil
	}).WithSearch(func() ([]driver.MetricIdentifier, error) { return ids, nil })

	items, err := ev.ResolveAll("e")
	require.NoError(t, err)
	require.Len(t, items, 2)

	// Sorted by namespace, metric name and dimensions.
	assert.Equal(t, "A a", items[0].Label)
	assert.Equal(t, "Z b", items[1].Label)
	assert.Equal(t, "Maximum", seen[0].Stat)
	assert.Equal(t, 120, seen[0].Period)

	// Without a stat or period the call uses Average and the request period (or 300).
	seen = nil
	qs = []driver.MetricDataQuery{{ID: "e", Expression: `SEARCH('{N,Host}')`}}

	_, err = metricmath.New(qs, func(ms *driver.MetricStat, period int) (metricmath.Series, error) {
		cp := *ms
		cp.Period = period
		seen = append(seen, cp)

		return ser(0, 1), nil
	}).WithSearch(func() ([]driver.MetricIdentifier, error) { return ids, nil }).ResolveAll("e")
	require.NoError(t, err)
	assert.Equal(t, "Average", seen[0].Stat)
	assert.Equal(t, 300, seen[0].Period)
}

func TestSearchWithoutSearcherIsEmpty(t *testing.T) {
	qs := []driver.MetricDataQuery{{ID: "e", Expression: `SEARCH('{N,Host}', 'Sum')`}}

	items, err := metricmath.New(qs, nil).ResolveAll("e")
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestSumOfSearch(t *testing.T) {
	ids := []driver.MetricIdentifier{
		{Namespace: "N", MetricName: "M", Dimensions: map[string]string{"H": "a"}},
		{Namespace: "N", MetricName: "M", Dimensions: map[string]string{"H": "b"}},
	}
	qs := []driver.MetricDataQuery{
		{ID: "s", Expression: `SEARCH('{N,H}', 'Sum', 60)`, ReturnData: boolPtr(false)},
		{ID: "e", Expression: `SUM(s)`},
	}

	ev := metricmath.New(qs, func(ms *driver.MetricStat, _ int) (metricmath.Series, error) {
		if ms.Dimensions["H"] == "a" {
			return ser(0, 1, 1, 2), nil
		}

		return ser(0, 10), nil
	}).WithSearch(func() ([]driver.MetricIdentifier, error) { return ids, nil })

	s, err := ev.Resolve("e")
	require.NoError(t, err)
	assert.Equal(t, []float64{0, 11, 1, 2}, points(s))
}

func TestValidateErrors(t *testing.T) {
	m := driver.MetricDataQuery{ID: "m1", MetricStat: stat("A", 60), ReturnData: boolPtr(false)}

	tests := []struct {
		name string
		expr string
		want string
	}{
		{"empty", "  ", "empty"},
		{"unbalanced paren", "(m1 + 1", "expected ')'"},
		{"unknown function", "FOO(m1)", "unknown function FOO"},
		{"lowercase function", "sum(m1)", "unknown function sum"},
		{"too few arguments", "FILL(m1)", "FILL takes"},
		{"IF with one argument", "IF(m1)", "IF takes"},
		{"SLICE with one argument", "SLICE(m1)", "SLICE takes"},
		{"SORT missing order", "SORT([m1], AVG)", "SORT takes"},
		{"SORT bad function", "SORT([m1], m1, ASC)", "AVG, MIN, MAX or SUM"},
		{"SORT on a series", "SORT(m1, AVG, ASC)", "SORT expects an array"},
		{"unknown reference", "m1 + nothere", "unrecognized metric 'nothere'"},
		{"trailing token", "m1 m1", "unexpected name"},
		{"unterminated string", "SUM(METRICS('abc))", "unexpected"},
		{"bad number", "m1 + 1..2", "unexpected"},
		{"scalar result", "AVG(m1)", "final result"},
		{"constant result", "5", "final result"},
		{"PERIOD of an expression", "PERIOD(e2)", "PERIOD needs the Id of a metric"},
		{"two arrays", "[m1] + [m1]", "two arrays"},
		{"FILL bad keyword", "FILL(m1, ASC)", "FILL needs"},
		{"METRICS with a number", "METRICS(5)", "METRICS expects"},
		{"band not whole", "ANOMALY_DETECTION_BAND(m1) + 1", "ANOMALY_DETECTION_BAND"},
		{"search without schema or term", "SEARCH('  ', 'Sum')", "needs a metric schema"},
		{"search unclosed schema", "SEARCH('{N,A', 'Sum')", "closing brace"},
		{"search unclosed quote", `SEARCH('"abc', 'Sum')`, "not closed"},
		{"search unclosed paren", "SEARCH('(a OR b', 'Sum')", "closing parenthesis"},
		{"search not a string", "SEARCH(m1, 'Sum')", "SEARCH expects string"},
		{"IF on an array", "IF([m1], 1, 0)", "IF expects"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e2 := driver.MetricDataQuery{ID: "e2", Expression: "m1 + 1", ReturnData: boolPtr(false)}
			q := driver.MetricDataQuery{ID: "e", Expression: tc.expr}

			err := metricmath.Validate([]driver.MetricDataQuery{m, e2, q}, metricmath.ValidateOptions{})
			require.Error(t, err)

			var ee *metricmath.ExprError
			require.ErrorAs(t, err, &ee)
			assert.Equal(t, "e", ee.ID)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "Error in expression 'e': ")
		})
	}
}

func TestValidateAcceptsGoodExpressions(t *testing.T) {
	m := driver.MetricDataQuery{ID: "m1", MetricStat: stat("A", 60), ReturnData: boolPtr(false)}

	for _, expr := range []string{
		"m1 * 2", "FILL(m1, REPEAT)", "FILL(m1, LINEAR)", "FILL(m1, MIN(m1))", "IF(m1 > 1, m1)", "IF(m1, 1, 0)",
		"SUM(METRICS())", "METRICS()/100", "SORT(METRICS(), AVG, DESC, 3)", "SLICE(METRICS(), 1)", "m1/PERIOD(m1)",
		"TIME_SERIES(MAX(m1))", `SEARCH('{N,D} x', 'Sum', 60)`, "ANOMALY_DETECTION_BAND(m1, 3)", "-m1", "m1 ^ 2",
		"SUM(-[m1, m1])", "FIRST(SORT([m1,m1], SUM, ASC))", "DAY(m1) == 2 && 1", "m1 > 1 AND m1 < 5",
	} {
		q := driver.MetricDataQuery{ID: "e", Expression: expr}
		assert.NoError(t, metricmath.Validate([]driver.MetricDataQuery{m, q}, metricmath.ValidateOptions{}), expr)
	}

	// A scalar helper that returns no data is fine.
	h := driver.MetricDataQuery{ID: "h", Expression: "AVG(m1)", ReturnData: boolPtr(false)}
	assert.NoError(t, metricmath.Validate([]driver.MetricDataQuery{m, h}, metricmath.ValidateOptions{}))
}

func TestValidateAlarmRules(t *testing.T) {
	m := driver.MetricDataQuery{ID: "m1", MetricStat: stat("A", 60), ReturnData: boolPtr(false)}
	alarm := metricmath.ValidateOptions{Alarm: true}

	check := func(expr string, opts metricmath.ValidateOptions) error {
		return metricmath.Validate([]driver.MetricDataQuery{m, {ID: "e", Expression: expr}}, opts)
	}

	assert.Error(t, check("SEARCH('{N,D}', 'Sum')", alarm))
	assert.Error(t, check("SUM(SEARCH('{N,D}', 'Sum'))", alarm))
	assert.Error(t, check("METRICS()", alarm))
	assert.Error(t, check("FILL(METRICS(), 0)", alarm))
	assert.NoError(t, check("SUM(METRICS())", alarm))
	assert.NoError(t, check("IF(m1 > 1, 1, 0)", alarm))
	assert.NoError(t, check("METRICS()", metricmath.ValidateOptions{}))

	// A band is a pair of series and is allowed as an alarm threshold.
	band := []driver.MetricDataQuery{
		{ID: "m1", MetricStat: stat("A", 60)},
		{ID: "b", Expression: "ANOMALY_DETECTION_BAND(m1)"},
	}
	assert.NoError(t, metricmath.Validate(band, metricmath.ValidateOptions{Alarm: true, ThresholdID: "b"}))

	det := metricmath.ValidateOptions{Detector: true}
	assert.Error(t, check("SUM(METRICS())", det))
	assert.NoError(t, check("m1 * 2", det))
}

func TestReferencesOfFunctions(t *testing.T) {
	ids, ok := metricmath.References("IF(m1 > m2, SUM([m3, m4]), FILL(m5, REPEAT))")
	require.True(t, ok)
	assert.Equal(t, []string{"m1", "m2", "m3", "m4", "m5"}, ids)

	ids, ok = metricmath.References(`SEARCH('{N,D}', 'Sum') + 1`)
	require.True(t, ok)
	assert.Empty(t, ids)
}

func TestCycleThroughFunctions(t *testing.T) {
	qs := []driver.MetricDataQuery{
		{ID: "e1", Expression: "SUM([e2])"},
		{ID: "e2", Expression: "FILL(e1, 0)"},
	}

	id, ok := metricmath.Cycle(qs)
	assert.True(t, ok)
	assert.NotEmpty(t, id)
}
