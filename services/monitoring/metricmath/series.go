package metricmath

import (
	"math"
	"sort"
	"time"
)

// LabeledSeries is one series of a result. Label is empty unless the series
// comes from METRICS() or SEARCH() and has a label of its own.
type LabeledSeries struct {
	Series
	Label string
}

// vtype is the static type of an expression value.
type vtype int

const (
	tScalar  vtype = iota + 1 // S: one number
	tSeries                   // TS: one time series
	tArray                    // TS[]: an array of time series
	tString                   // a string literal
	tKeyword                  // REPEAT, LINEAR, ASC, DESC, AVG, MIN, MAX, SUM
)

func (t vtype) String() string {
	switch t {
	case tScalar:
		return "scalar"
	case tSeries:
		return "time series"
	case tArray:
		return "array of time series"
	case tString:
		return "string"
	case tKeyword:
		return "keyword"
	default:
		return "unknown"
	}
}

// result is the value of an expression. A scalar has no items, a series has
// one and an array has any number.
type result struct {
	kind   vtype
	scalar float64
	str    string
	items  []LabeledSeries
	// period is the period SEARCH read its series at. Functions and operators
	// pass it on. It is 0 for other results and for a mix of periods.
	period int
}

func scalarResult(v float64) result { return result{kind: tScalar, scalar: v} }

func seriesResult(s Series) result {
	return result{kind: tSeries, items: []LabeledSeries{{Series: s}}}
}

func arrayResult(items []LabeledSeries) result { return result{kind: tArray, items: items} }

// withPeriod returns r with its series marked as read at period.
func (r result) withPeriod(period int) result {
	r.period = period

	return r
}

// commonPeriod is the period the operands share, ignoring scalars. It is 0
// when they differ, so FILL falls back to the grid of the entry.
func commonPeriod(operands ...result) int {
	period, seen := 0, false

	for _, r := range operands {
		if r.kind == tScalar {
			continue
		}

		if seen && r.period != period {
			return 0
		}

		period, seen = r.period, true
	}

	return period
}

// asItems renders a result as series. A scalar becomes a single point, so a
// constant expression still returns a value row.
func (r result) asItems() []LabeledSeries {
	if r.kind == tScalar {
		if math.IsNaN(r.scalar) {
			return []LabeledSeries{{Series: emptySeries()}}
		}

		return []LabeledSeries{{Series: Series{Timestamps: []time.Time{{}}, Values: []float64{r.scalar}}}}
	}

	return r.items
}

// first returns the only series of a series result, or an empty series.
func (r result) first() Series {
	if len(r.items) == 0 {
		return Series{Timestamps: []time.Time{}, Values: []float64{}}
	}

	return r.items[0].Series
}

// mapItems applies f to every series and keeps the result's kind.
func (r result) mapItems(f func(LabeledSeries) LabeledSeries) result {
	out := make([]LabeledSeries, len(r.items))
	for i, it := range r.items {
		out[i] = f(it)
	}

	return result{kind: r.kind, items: out, period: r.period}
}

func emptySeries() Series { return Series{Timestamps: []time.Time{}, Values: []float64{}} }

// sortedSeries returns a copy ordered by time. Equal timestamps keep their order.
func sortedSeries(s Series) Series {
	n := len(s.Timestamps)
	order := make([]int, n)

	for i := range order {
		order[i] = i
	}

	sort.SliceStable(order, func(a, b int) bool { return s.Timestamps[order[a]].Before(s.Timestamps[order[b]]) })

	out := Series{Timestamps: make([]time.Time, n), Values: make([]float64, n)}
	for i, j := range order {
		out.Timestamps[i], out.Values[i] = s.Timestamps[j], s.Values[j]
	}

	return out
}

func pointMap(s Series) map[int64]float64 {
	m := make(map[int64]float64, len(s.Timestamps))
	for i, ts := range s.Timestamps {
		m[ts.UnixNano()] = s.Values[i]
	}

	return m
}

// unionTimes returns every timestamp of the series once, oldest first.
func unionTimes(items []LabeledSeries) []time.Time {
	seen := map[int64]bool{}

	var out []time.Time

	for _, it := range items {
		for _, ts := range it.Timestamps {
			if !seen[ts.UnixNano()] {
				seen[ts.UnixNano()] = true

				out = append(out, ts)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })

	return out
}

// finite reports whether v can be returned as a data point.
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// truthy is the IF and logical rule: zero is false, any other value is true.
func truthy(v float64) bool { return v != 0 }

func boolValue(b bool) float64 {
	if b {
		return 1
	}

	return 0
}

// apply computes one binary operation. ok is false when the point is dropped,
// which is a division by zero or a result that is not a number.
func apply(op string, a, b float64) (v float64, ok bool) {
	if op == "/" && b == 0 {
		return 0, false
	}

	if op == opAnd || op == opOr {
		return logical(op, a, b), true
	}

	if cmp, isCmp := compare(op, a, b); isCmp {
		return cmp, true
	}

	v = arithmetic(op, a, b)

	return v, finite(v)
}

func arithmetic(op string, a, b float64) float64 {
	switch op {
	case "+":
		return a + b
	case "-":
		return a - b
	case "*":
		return a * b
	case "/":
		return a / b
	case "^":
		return math.Pow(a, b)
	}

	return 0
}

// compare computes a comparison or logical operator. isCmp is false for the
// arithmetic operators.
func compare(op string, a, b float64) (v float64, isCmp bool) {
	switch op {
	case "<":
		return boolValue(a < b), true
	case opLE:
		return boolValue(a <= b), true
	case ">":
		return boolValue(a > b), true
	case opGE:
		return boolValue(a >= b), true
	case opEQ:
		return boolValue(a == b), true
	case opNE:
		return boolValue(a != b), true
	}

	return 0, false
}

func logical(op string, a, b float64) float64 {
	if op == opAnd {
		return boolValue(truthy(a) && truthy(b))
	}

	return boolValue(truthy(a) || truthy(b))
}

// combine applies a binary operator. A missing point of one series counts as
// 0 when both operands are series. A scalar meets every point of a series. An
// array applies the operator to each of its series.
func combine(op string, left, right result) (result, error) {
	switch {
	case left.kind == tArray && right.kind == tArray:
		return result{}, errArrayOperands
	case left.kind == tArray:
		return left.mapItems(func(it LabeledSeries) LabeledSeries {
			return LabeledSeries{Series: combineOne(op, resultOf(it), right), Label: it.Label}
		}), nil
	case right.kind == tArray:
		return right.mapItems(func(it LabeledSeries) LabeledSeries {
			return LabeledSeries{Series: combineOne(op, left, resultOf(it)), Label: it.Label}
		}), nil
	case left.kind == tScalar && right.kind == tScalar:
		v, ok := apply(op, left.scalar, right.scalar)
		if !ok {
			v = math.NaN()
		}

		return scalarResult(v), nil
	}

	return seriesResult(combineOne(op, left, right)).withPeriod(commonPeriod(left, right)), nil
}

func resultOf(it LabeledSeries) result { return seriesResult(it.Series) }

// combineOne combines two operands of which at most one is a scalar and none
// is an array.
func combineOne(op string, left, right result) Series {
	switch {
	case left.kind == tScalar:
		return mapPoints(right.first(), func(v float64) (float64, bool) { return apply(op, left.scalar, v) })
	case right.kind == tScalar:
		return mapPoints(left.first(), func(v float64) (float64, bool) { return apply(op, v, right.scalar) })
	}

	l, r := left.first(), right.first()
	lm, rm := pointMap(l), pointMap(r)
	out := emptySeries()

	for _, ts := range unionTimes([]LabeledSeries{{Series: l}, {Series: r}}) {
		if v, ok := apply(op, lm[ts.UnixNano()], rm[ts.UnixNano()]); ok {
			out.Timestamps = append(out.Timestamps, ts)
			out.Values = append(out.Values, v)
		}
	}

	return out
}

// mapPoints applies f to every point and drops the points f rejects.
func mapPoints(s Series, f func(float64) (float64, bool)) Series {
	out := Series{Timestamps: make([]time.Time, 0, len(s.Values)), Values: make([]float64, 0, len(s.Values))}

	for i, v := range s.Values {
		if nv, ok := f(v); ok {
			out.Timestamps = append(out.Timestamps, s.Timestamps[i])
			out.Values = append(out.Values, nv)
		}
	}

	return out
}
