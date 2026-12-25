package metricmath

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// funcSpec describes one metric-math function. sig checks the argument
// types, with no data, and returns the result type. eval computes it.
type funcSpec struct {
	minArgs, maxArgs int
	sig              func(t *typer, args []node, types []vtype) (vtype, error)
	eval             func(s scope, args []node) (result, error)
}

// lookupFunc returns the function called name. Names are uppercase.
//
//nolint:gocyclo,funlen // a flat dispatch over the function names of the reference.
func lookupFunc(name string) (funcSpec, bool) {
	switch name {
	case "ABS":
		return pointFunc(func(v float64) (float64, bool) { return math.Abs(v), true }), true
	case "CEIL":
		return pointFunc(func(v float64) (float64, bool) { return math.Ceil(v), true }), true
	case "FLOOR":
		return pointFunc(func(v float64) (float64, bool) { return math.Floor(v), true }), true
	case "LOG":
		return pointFunc(func(v float64) (float64, bool) { return math.Log(v), v > 0 }), true
	case "LOG10":
		return pointFunc(func(v float64) (float64, bool) { return math.Log10(v), v > 0 }), true
	case "RATE":
		return seqFunc(rateOf), true
	case "DIFF":
		return seqFunc(diffOf), true
	case "DIFF_TIME":
		return seqFunc(diffTimeOf), true
	case "RUNNING_SUM":
		return seqFunc(runningSumOf), true
	case fnSum:
		return aggFunc(sumOf), true
	case fnAvg:
		return aggFunc(avgOf), true
	case fnMin:
		return aggFunc(minOf), true
	case fnMax:
		return aggFunc(maxOf), true
	case "STDDEV":
		return aggFunc(stddevOf), true
	case "DATAPOINT_COUNT":
		return countFunc(), true
	case "METRIC_COUNT":
		return metricCountFunc(), true
	case "FIRST":
		return pickFunc(false), true
	case "LAST":
		return pickFunc(true), true
	case "REMOVE_EMPTY":
		return removeEmptyFunc(), true
	case "SORT":
		return sortFunc(), true
	case "SLICE":
		return sliceFunc(), true
	case "FILL":
		return fillFunc(), true
	case "IF":
		return ifFunc(), true
	case "PERIOD":
		return periodFunc(), true
	case "TIME_SERIES":
		return timeSeriesFunc(), true
	case fnMetrics:
		return metricsFunc(), true
	case fnSearch:
		return searchFunc(), true
	}

	return dateFuncByName(name)
}

func dateFuncByName(name string) (funcSpec, bool) {
	var f func(time.Time) float64

	switch name {
	case "MINUTE":
		f = func(t time.Time) float64 { return float64(t.Minute()) }
	case "HOUR":
		f = func(t time.Time) float64 { return float64(t.Hour()) }
	case "DAY":
		f = func(t time.Time) float64 { return float64((int(t.Weekday())+6)%7 + 1) }
	case "DATE":
		f = func(t time.Time) float64 { return float64(t.Day()) }
	case "MONTH":
		f = func(t time.Time) float64 { return float64(t.Month()) }
	case "YEAR":
		f = func(t time.Time) float64 { return float64(t.Year()) }
	case "EPOCH":
		f = func(t time.Time) float64 { return float64(t.Unix()) }
	default:
		return funcSpec{}, false
	}

	return dateFunc(f), true
}

func typeError(name, want string, got vtype) error {
	return fmt.Errorf("%w: %s expects %s but got %s", errMathParse, name, want, got)
}

// sigMapper types a function that maps TS to TS and TS[] to TS[].
func sigMapper(name string) func(*typer, []node, []vtype) (vtype, error) {
	return func(_ *typer, _ []node, ts []vtype) (vtype, error) {
		if ts[0] != tSeries && ts[0] != tArray {
			return 0, typeError(name, "a time series or an array of time series", ts[0])
		}

		return ts[0], nil
	}
}

// sigReducer types a function that maps TS to S and TS[] to TS.
func sigReducer(name string) func(*typer, []node, []vtype) (vtype, error) {
	return func(_ *typer, _ []node, ts []vtype) (vtype, error) {
		if ts[0] == tSeries {
			return tScalar, nil
		}

		if ts[0] == tArray {
			return tSeries, nil
		}

		return 0, typeError(name, "a time series or an array of time series", ts[0])
	}
}

func evalOne(s scope, args []node) (result, error) { return args[0].evaluate(s) }

func pointFunc(f func(float64) (float64, bool)) funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: sigMapper("this function"),
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)
			if err != nil {
				return result{}, err
			}

			return r.mapItems(func(it LabeledSeries) LabeledSeries {
				return LabeledSeries{Series: mapPoints(it.Series, f), Label: it.Label}
			}), nil
		},
	}
}

func seqFunc(f func(Series) Series) funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: sigMapper("this function"),
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)
			if err != nil {
				return result{}, err
			}

			return r.mapItems(func(it LabeledSeries) LabeledSeries {
				return LabeledSeries{Series: f(sortedSeries(it.Series)), Label: it.Label}
			}), nil
		},
	}
}

// rateOf is the change per second between a point and the one before it.
// The first point has no predecessor and is left out.
func rateOf(s Series) Series {
	return pairs(s, func(dv, dt float64) (float64, bool) { return dv / dt, dt != 0 })
}

func diffOf(s Series) Series {
	return pairs(s, func(dv, _ float64) (float64, bool) { return dv, true })
}

func diffTimeOf(s Series) Series {
	return pairs(s, func(_, dt float64) (float64, bool) { return dt, true })
}

func pairs(s Series, f func(dv, dt float64) (float64, bool)) Series {
	out := emptySeries()

	for i := 1; i < len(s.Values); i++ {
		dt := s.Timestamps[i].Sub(s.Timestamps[i-1]).Seconds()
		if v, ok := f(s.Values[i]-s.Values[i-1], dt); ok && finite(v) {
			out.Timestamps = append(out.Timestamps, s.Timestamps[i])
			out.Values = append(out.Values, v)
		}
	}

	return out
}

func runningSumOf(s Series) Series {
	out := Series{Timestamps: append([]time.Time{}, s.Timestamps...), Values: make([]float64, len(s.Values))}
	sum := 0.0

	for i, v := range s.Values {
		sum += v
		out.Values[i] = sum
	}

	return out
}

func sumOf(v []float64) float64 {
	t := 0.0
	for _, x := range v {
		t += x
	}

	return t
}

func avgOf(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}

	return sumOf(v) / float64(len(v))
}

func minOf(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}

	m := v[0]
	for _, x := range v[1:] {
		m = math.Min(m, x)
	}

	return m
}

func maxOf(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}

	m := v[0]
	for _, x := range v[1:] {
		m = math.Max(m, x)
	}

	return m
}

// stddevOf is the population standard deviation. The reference does not say
// whether it is the population or the sample one.
func stddevOf(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}

	mean, sq := avgOf(v), 0.0
	for _, x := range v {
		sq += (x - mean) * (x - mean)
	}

	return math.Sqrt(sq / float64(len(v)))
}

// atEachTime calls reduce with the value of every series at each timestamp.
// A series with no point there counts as 0.
func atEachTime(items []LabeledSeries, reduce func([]float64) float64) Series {
	maps := make([]map[int64]float64, len(items))
	for i, it := range items {
		maps[i] = pointMap(it.Series)
	}

	out := emptySeries()

	for _, ts := range unionTimes(items) {
		vals := make([]float64, len(items))
		for i := range items {
			vals[i] = maps[i][ts.UnixNano()]
		}

		if v := reduce(vals); finite(v) {
			out.Timestamps = append(out.Timestamps, ts)
			out.Values = append(out.Values, v)
		}
	}

	return out
}

func aggFunc(reduce func([]float64) float64) funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: sigReducer("this function"),
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)
			if err != nil {
				return result{}, err
			}

			if r.kind == tArray {
				return seriesResult(atEachTime(r.items, reduce)).withPeriod(r.period), nil
			}

			return scalarResult(reduce(r.first().Values)), nil
		},
	}
}

func countFunc() funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: sigReducer("DATAPOINT_COUNT"),
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)
			if err != nil {
				return result{}, err
			}

			if r.kind == tArray {
				maps := make([]map[int64]float64, len(r.items))
				for i, it := range r.items {
					maps[i] = pointMap(it.Series)
				}

				out := emptySeries()

				for _, ts := range unionTimes(r.items) {
					n := 0

					for _, m := range maps {
						if _, ok := m[ts.UnixNano()]; ok {
							n++
						}
					}

					out.Timestamps = append(out.Timestamps, ts)
					out.Values = append(out.Values, float64(n))
				}

				return seriesResult(out).withPeriod(r.period), nil
			}

			return scalarResult(float64(len(r.first().Values))), nil
		},
	}
}

func arraySig(name string, out vtype) func(*typer, []node, []vtype) (vtype, error) {
	return func(_ *typer, _ []node, ts []vtype) (vtype, error) {
		if ts[0] != tArray {
			return 0, typeError(name, "an array of time series", ts[0])
		}

		return out, nil
	}
}

func metricCountFunc() funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: arraySig("METRIC_COUNT", tScalar),
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)

			return scalarResult(float64(len(r.items))), err
		},
	}
}

func pickFunc(last bool) funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: arraySig("FIRST/LAST", tSeries),
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)
			if err != nil || len(r.items) == 0 {
				return seriesResult(emptySeries()).withPeriod(r.period), err
			}

			if last {
				return seriesResult(r.items[len(r.items)-1].Series).withPeriod(r.period), nil
			}

			return seriesResult(r.items[0].Series).withPeriod(r.period), nil
		},
	}
}

func removeEmptyFunc() funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: arraySig("REMOVE_EMPTY", tArray),
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)
			if err != nil {
				return result{}, err
			}

			var out []LabeledSeries

			for _, it := range r.items {
				if len(it.Values) > 0 {
					out = append(out, it)
				}
			}

			return arrayResult(out).withPeriod(r.period), nil
		},
	}
}

// reducerByKeyword maps the SORT function keywords to reducers.
func reducerByKeyword(name string) (func([]float64) float64, bool) {
	switch name {
	case fnAvg:
		return avgOf, true
	case fnMin:
		return minOf, true
	case fnMax:
		return maxOf, true
	case fnSum:
		return sumOf, true
	}

	return nil, false
}

func keywordArg(args []node, i int) string {
	if k, ok := args[i].(keywordNode); ok {
		return k.name
	}

	return ""
}

func sortFunc() funcSpec {
	return funcSpec{
		minArgs: 3, maxArgs: 4,
		sig: func(_ *typer, args []node, ts []vtype) (vtype, error) {
			if ts[0] != tArray {
				return 0, typeError("SORT", "an array of time series", ts[0])
			}

			if _, ok := reducerByKeyword(keywordArg(args, 1)); !ok {
				return 0, fmt.Errorf("%w: SORT needs AVG, MIN, MAX or SUM as its second argument", errMathParse)
			}

			if o := keywordArg(args, sortOrderArg); o != kwAsc && o != kwDesc {
				return 0, fmt.Errorf("%w: SORT needs ASC or DESC as its third argument", errMathParse)
			}

			if len(ts) == 4 && ts[3] != tScalar {
				return 0, typeError("SORT limit", "a number", ts[3])
			}

			return tArray, nil
		},
		eval: evalSort,
	}
}

func evalSort(s scope, args []node) (result, error) {
	r, err := args[0].evaluate(s)
	if err != nil {
		return result{}, err
	}

	reduce, _ := reducerByKeyword(keywordArg(args, 1))
	desc := keywordArg(args, sortOrderArg) == kwDesc
	items := make([]LabeledSeries, len(r.items))
	copy(items, r.items)

	keys := make(map[*LabeledSeries]float64, len(items))

	for i := range items {
		keys[&items[i]] = reduce(items[i].Values)
	}

	idx := make([]int, len(items))
	for i := range idx {
		idx[i] = i
	}

	sort.SliceStable(idx, func(a, b int) bool {
		ka, kb := keys[&items[idx[a]]], keys[&items[idx[b]]]
		if desc {
			return ka > kb
		}

		return ka < kb
	})

	out := make([]LabeledSeries, 0, len(items))
	for _, i := range idx {
		out = append(out, items[i])
	}

	if len(args) == sortArgsWithLimit {
		limit, err := scalarArg(s, args[3])
		if err != nil {
			return result{}, err
		}

		out = out[:min(len(out), max(int(limit), 0))]
	}

	return arrayResult(out).withPeriod(r.period), nil
}

// scalarArg evaluates an argument that must be a number.
func scalarArg(s scope, n node) (float64, error) {
	r, err := n.evaluate(s)
	if err != nil {
		return 0, err
	}

	if r.kind != tScalar {
		return 0, typeError("argument", "a number", r.kind)
	}

	return r.scalar, nil
}

func sliceFunc() funcSpec {
	return funcSpec{
		minArgs: 2, maxArgs: 3,
		sig: func(_ *typer, _ []node, ts []vtype) (vtype, error) {
			if ts[0] != tArray {
				return 0, typeError("SLICE", "an array of time series", ts[0])
			}

			for _, t := range ts[1:] {
				if t != tScalar {
					return 0, typeError("SLICE index", "a number", t)
				}
			}

			return tArray, nil
		},
		eval: func(s scope, args []node) (result, error) {
			r, err := args[0].evaluate(s)
			if err != nil {
				return result{}, err
			}

			from, err := scalarArg(s, args[1])
			if err != nil {
				return result{}, err
			}

			to := float64(len(r.items))

			if len(args) == sliceArgsWithEnd {
				if to, err = scalarArg(s, args[2]); err != nil {
					return result{}, err
				}
			}

			lo := min(max(int(from), 0), len(r.items))
			hi := min(max(int(to), lo), len(r.items))

			return arrayResult(append([]LabeledSeries{}, r.items[lo:hi]...)).withPeriod(r.period), nil
		},
	}
}

// gridPeriod is the step of the timestamps a series should have: the period
// asked for, else the period of the entry being evaluated, else the gap
// between the points, else the first metric period of the list, else 60.
func (e *Evaluator) gridPeriod(s scope, ser Series) int {
	if s.period > 0 {
		return s.period
	}

	if s.hint > 0 {
		return s.hint
	}

	if gap := smallestGap(ser); gap > 0 {
		return gap
	}

	for i := range e.queries {
		if ms := e.queries[i].MetricStat; ms != nil && ms.Period > 0 {
			return ms.Period
		}
	}

	return defaultGridPeriod
}

// smallestGap is the least positive distance in seconds between two points.
func smallestGap(ser Series) int {
	sorted := sortedSeries(ser)
	gap := 0

	for i := 1; i < len(sorted.Timestamps); i++ {
		if d := int(sorted.Timestamps[i].Sub(sorted.Timestamps[i-1]).Seconds()); d > 0 && (gap == 0 || d < gap) {
			gap = d
		}
	}

	return gap
}

// defaultGridPeriod is the step when nothing says otherwise.
const defaultGridPeriod = 60

// gridOf is the scope to lay out the timestamps of r with. SEARCH results
// use the period SEARCH read them at.
func (s scope) gridOf(r result) scope {
	if r.period > 0 {
		s.period = r.period
	}

	return s
}

// gridTimes lists the timestamps a series has when it has no gaps: every
// period step, lined up with its own points, across the evaluator's window.
// Without a window it spans the series itself.
func (e *Evaluator) gridTimes(s scope, ser Series) []time.Time {
	d := secondsOf(e.gridPeriod(s, ser))
	sorted := sortedSeries(ser)
	windowed := !e.start.IsZero() && !e.end.IsZero()

	if len(sorted.Timestamps) == 0 {
		if !windowed {
			return nil
		}

		return stepTimes(alignUp(e.start, d), e.end, d, false)
	}

	first, last := sorted.Timestamps[0], sorted.Timestamps[len(sorted.Timestamps)-1]
	lo, hi, inclusive := first, last, true

	if windowed {
		lo, hi, inclusive = e.start, e.end, false
	}

	start := first
	if lo.Before(first) {
		start = first.Add(-(first.Sub(lo) / d) * d)
	}

	return stepTimes(start, hi, d, inclusive)
}

func stepTimes(from, to time.Time, d time.Duration, inclusive bool) []time.Time {
	var out []time.Time

	for t := from; t.Before(to) || (inclusive && t.Equal(to)); t = t.Add(d) {
		out = append(out, t)
	}

	return out
}

// alignUp returns the first multiple of d since the Unix epoch at or after t.
func alignUp(t time.Time, d time.Duration) time.Time {
	n := t.UnixNano()
	step := d.Nanoseconds()

	if r := n % step; r != 0 {
		n += step - r
	}

	return time.Unix(0, n).UTC()
}

func dateFunc(f func(time.Time) float64) funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: func(_ *typer, _ []node, ts []vtype) (vtype, error) {
			if ts[0] != tSeries {
				return 0, typeError("this function", "a time series", ts[0])
			}

			return tSeries, nil
		},
		eval: func(s scope, args []node) (result, error) {
			r, err := evalOne(s, args)
			if err != nil {
				return result{}, err
			}

			out := emptySeries()

			for _, ts := range s.e.gridTimes(s.gridOf(r), r.first()) {
				out.Timestamps = append(out.Timestamps, ts)
				out.Values = append(out.Values, f(ts.UTC()))
			}

			return seriesResult(out).withPeriod(r.period), nil
		},
	}
}

func timeSeriesFunc() funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: func(_ *typer, _ []node, ts []vtype) (vtype, error) {
			if ts[0] != tScalar {
				return 0, typeError("TIME_SERIES", "a number", ts[0])
			}

			return tSeries, nil
		},
		eval: func(s scope, args []node) (result, error) {
			v, err := scalarArg(s, args[0])
			if err != nil {
				return result{}, err
			}

			out := emptySeries()

			for _, ts := range s.e.gridTimes(s, emptySeries()) {
				out.Timestamps = append(out.Timestamps, ts)
				out.Values = append(out.Values, v)
			}

			return seriesResult(out), nil
		},
	}
}

func periodFunc() funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 1,
		sig: func(t *typer, args []node, _ []vtype) (vtype, error) {
			if q := metricStatOf(t.byID, args[0]); q == nil {
				return 0, fmt.Errorf("%w: PERIOD needs the Id of a metric, not an expression", errMathParse)
			}

			return tScalar, nil
		},
		eval: func(s scope, args []node) (result, error) {
			q := metricStatOf(s.e.byID, args[0])
			if q == nil {
				return result{}, fmt.Errorf("%w: PERIOD needs the Id of a metric", errMathParse)
			}

			if s.period > 0 {
				return scalarResult(float64(s.period)), nil
			}

			return scalarResult(float64(q.MetricStat.Period)), nil
		},
	}
}

// metricStatOf returns the MetricStat entry a reference node names.
func metricStatOf(byID map[string]*driver.MetricDataQuery, n node) *driver.MetricDataQuery {
	ref, ok := n.(refNode)
	if !ok {
		return nil
	}

	if q := byID[ref.id]; q != nil && q.MetricStat != nil {
		return q
	}

	return nil
}

func ifFunc() funcSpec {
	return funcSpec{
		minArgs: 2, maxArgs: 3,
		sig: func(_ *typer, _ []node, ts []vtype) (vtype, error) {
			allScalar := true

			for _, t := range ts {
				if t != tScalar && t != tSeries {
					return 0, typeError("IF", "a number or a time series", t)
				}

				allScalar = allScalar && t == tScalar
			}

			if allScalar {
				return tScalar, nil
			}

			return tSeries, nil
		},
		eval: evalIf,
	}
}

func evalIf(s scope, args []node) (result, error) {
	cond, err := args[0].evaluate(s)
	if err != nil {
		return result{}, err
	}

	a, err := args[1].evaluate(s)
	if err != nil {
		return result{}, err
	}

	var b result

	hasElse := len(args) == 3
	if hasElse {
		if b, err = args[2].evaluate(s); err != nil {
			return result{}, err
		}
	}

	if cond.kind == tScalar {
		switch {
		case truthy(cond.scalar):
			return a, nil
		case hasElse:
			return b, nil
		default:
			return seriesResult(emptySeries()), nil
		}
	}

	// The points of the result are those of the condition.
	return seriesResult(ifPoints(cond.first(), a, b, hasElse)).withPeriod(cond.period), nil
}

// ifPoints picks a value for each point of the condition series. A point the
// chosen series has no value for counts as 0, except that a series else
// branch under a number then branch drops the point, as in the reference.
func ifPoints(cond Series, a, b result, hasElse bool) Series {
	am, bm := pointMap(a.first()), pointMap(b.first())
	sorted := sortedSeries(cond)
	out := emptySeries()

	for i, ts := range sorted.Timestamps {
		v, ok := 0.0, true

		switch {
		case truthy(sorted.Values[i]):
			v = branchValue(a, am, ts)
		case !hasElse:
			ok = false
		case b.kind == tScalar:
			v = b.scalar
		default:
			v, ok = bm[ts.UnixNano()]
			if !ok && a.kind != tScalar {
				v, ok = 0, true
			}
		}

		if ok && finite(v) {
			out.Timestamps = append(out.Timestamps, ts)
			out.Values = append(out.Values, v)
		}
	}

	return out
}

func branchValue(r result, m map[int64]float64, ts time.Time) float64 {
	if r.kind == tScalar {
		return r.scalar
	}

	return m[ts.UnixNano()]
}

func fillFunc() funcSpec {
	return funcSpec{
		minArgs: 2, maxArgs: 2,
		sig: func(_ *typer, args []node, ts []vtype) (vtype, error) {
			if ts[0] != tSeries && ts[0] != tArray {
				return 0, typeError("FILL", "a time series or an array of time series", ts[0])
			}

			if k := keywordArg(args, 1); k != "" && k != kwRepeat && k != kwLinear {
				return 0, fmt.Errorf("%w: FILL needs a number, a metric, REPEAT or LINEAR as its second argument", errMathParse)
			}

			if ts[1] != tKeyword && ts[1] != tScalar && ts[1] != tSeries {
				return 0, typeError("FILL filler", "a number or a time series", ts[1])
			}

			return ts[0], nil
		},
		eval: evalFill,
	}
}

func evalFill(s scope, args []node) (result, error) {
	r, err := args[0].evaluate(s)
	if err != nil {
		return result{}, err
	}

	filler, err := args[1].evaluate(s)
	if err != nil {
		return result{}, err
	}

	grid := s.gridOf(r)

	return r.mapItems(func(it LabeledSeries) LabeledSeries {
		return LabeledSeries{Series: fillSeries(grid, it.Series, filler), Label: it.Label}
	}), nil
}

// fillSeries adds the missing points of ser. REPEAT repeats the last real
// value and gives nothing before the first one. LINEAR joins the real values
// on both sides of a gap and gives nothing outside the first and last. A
// number or another series gives its value at that time, or nothing.
func fillSeries(s scope, ser Series, filler result) Series {
	sorted := sortedSeries(ser)
	have := pointMap(sorted)
	times := unionTimes([]LabeledSeries{{Series: sorted}, {Series: Series{Timestamps: s.e.gridTimes(s, sorted)}}})
	fm := pointMap(filler.first())
	out := emptySeries()

	for i, ts := range times {
		v, ok := have[ts.UnixNano()]

		if !ok {
			v, ok = fillValue(filler, fm, times, have, i)
		}

		if ok {
			out.Timestamps = append(out.Timestamps, ts)
			out.Values = append(out.Values, v)
		}
	}

	return out
}

func fillValue(filler result, fm map[int64]float64, times []time.Time, have map[int64]float64, i int) (float64, bool) {
	switch {
	case filler.kind == tScalar:
		return filler.scalar, true
	case filler.kind == tSeries:
		v, ok := fm[times[i].UnixNano()]

		return v, ok
	case filler.str == kwRepeat:
		for j := i - 1; j >= 0; j-- {
			if v, ok := have[times[j].UnixNano()]; ok {
				return v, true
			}
		}
	default:
		return interpolate(times, have, i)
	}

	return 0, false
}

// interpolate joins the nearest real values before and after times[i].
func interpolate(times []time.Time, have map[int64]float64, i int) (float64, bool) {
	prev, next := -1, -1

	for j := i - 1; j >= 0 && prev < 0; j-- {
		if _, ok := have[times[j].UnixNano()]; ok {
			prev = j
		}
	}

	for j := i + 1; j < len(times) && next < 0; j++ {
		if _, ok := have[times[j].UnixNano()]; ok {
			next = j
		}
	}

	if prev < 0 || next < 0 {
		return 0, false
	}

	v0, v1 := have[times[prev].UnixNano()], have[times[next].UnixNano()]
	frac := float64(times[i].Sub(times[prev])) / float64(times[next].Sub(times[prev]))

	return v0 + (v1-v0)*frac, true
}

func metricsFunc() funcSpec {
	return funcSpec{
		minArgs: 0, maxArgs: -1,
		sig: func(_ *typer, _ []node, ts []vtype) (vtype, error) {
			for _, t := range ts {
				if t != tString {
					return 0, typeError("METRICS", "a string", t)
				}
			}

			return tArray, nil
		},
		eval: evalMetrics,
	}
}

// evalMetrics returns the MetricStat entries of the request, in request
// order. With strings it keeps those whose Id contains one of them.
func evalMetrics(s scope, args []node) (result, error) {
	var filters []string

	for _, a := range args {
		r, err := a.evaluate(s)
		if err != nil {
			return result{}, err
		}

		filters = append(filters, r.str)
	}

	var items []LabeledSeries

	for i := range s.e.queries {
		q := &s.e.queries[i]
		if q.MetricStat == nil || !idMatches(q.ID, filters) {
			continue
		}

		r, err := s.e.resolve(q.ID, s.period)
		if err != nil {
			return result{}, err
		}

		label := q.Label
		if label == "" {
			label = q.MetricStat.MetricName
		}

		items = append(items, LabeledSeries{Series: r.first(), Label: label})
	}

	return arrayResult(items), nil
}

func idMatches(id string, filters []string) bool {
	if len(filters) == 0 {
		return true
	}

	for _, f := range filters {
		if strings.Contains(id, f) {
			return true
		}
	}

	return false
}
