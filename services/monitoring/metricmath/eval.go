package metricmath

import (
	"math"
	"sort"
	"time"
)

// result is either a scalar constant or a resolved time series.
type result struct {
	isScalar bool
	scalar   float64
	series   Series
}

// asSeries renders a result as a series. A scalar becomes a single point, so
// a constant expression still returns a value row.
func (r result) asSeries() Series {
	if !r.isScalar {
		return r.series
	}

	if math.IsNaN(r.scalar) {
		return Series{Timestamps: []time.Time{}, Values: []float64{}}
	}

	return Series{Timestamps: []time.Time{{}}, Values: []float64{r.scalar}}
}

// combine applies a binary operator point by point. A scalar operand is used
// against every point of the other operand.
func combine(op byte, left, right result) result {
	if left.isScalar && right.isScalar {
		v, ok := applyOp(op, left.scalar, right.scalar)
		if !ok {
			v = math.NaN()
		}

		return result{isScalar: true, scalar: v}
	}

	if left.isScalar {
		return scalarSeries(op, left.scalar, right.series, true)
	}

	if right.isScalar {
		return scalarSeries(op, right.scalar, left.series, false)
	}

	return seriesSeries(op, left.series, right.series)
}

func scalarSeries(op byte, scalar float64, s Series, scalarLeft bool) result {
	out := Series{Timestamps: make([]time.Time, 0, len(s.Values)), Values: make([]float64, 0, len(s.Values))}

	for i, v := range s.Values {
		var nv float64

		var ok bool

		if scalarLeft {
			nv, ok = applyOp(op, scalar, v)
		} else {
			nv, ok = applyOp(op, v, scalar)
		}

		if ok {
			out.Timestamps = append(out.Timestamps, s.Timestamps[i])
			out.Values = append(out.Values, nv)
		}
	}

	return result{series: out}
}

// seriesSeries combines two series at every timestamp either has. A point
// one of them lacks counts as 0, as the metric math reference says. A point
// whose divisor is 0 is dropped.
func seriesSeries(op byte, left, right Series) result {
	leftAt := make(map[int64]float64, len(left.Timestamps))
	for i, ts := range left.Timestamps {
		leftAt[ts.UnixNano()] = left.Values[i]
	}

	rightAt := make(map[int64]float64, len(right.Timestamps))
	for i, ts := range right.Timestamps {
		rightAt[ts.UnixNano()] = right.Values[i]
	}

	seen := make(map[int64]bool, len(left.Timestamps)+len(right.Timestamps))
	times := make([]time.Time, 0, len(seen))

	for _, ts := range append(append([]time.Time{}, left.Timestamps...), right.Timestamps...) {
		if !seen[ts.UnixNano()] {
			seen[ts.UnixNano()] = true

			times = append(times, ts)
		}
	}

	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })

	out := Series{Timestamps: []time.Time{}, Values: []float64{}}

	for _, ts := range times {
		if v, ok := applyOp(op, leftAt[ts.UnixNano()], rightAt[ts.UnixNano()]); ok {
			out.Timestamps = append(out.Timestamps, ts)
			out.Values = append(out.Values, v)
		}
	}

	return result{series: out}
}

func applyOp(op byte, a, b float64) (float64, bool) {
	switch op {
	case '+':
		return a + b, true
	case '-':
		return a - b, true
	case '*':
		return a * b, true
	case '/':
		if b == 0 {
			return 0, false
		}

		return a / b, true
	default:
		return 0, false
	}
}

// scope is what a node evaluates against: the evaluator that resolves IDs
// and the period to read them at.
type scope struct {
	e      *Evaluator
	period int
}

// node is a parsed expression node.
type node interface {
	evaluate(s scope) (result, error)
}

type numberNode struct{ val float64 }

func (n numberNode) evaluate(scope) (result, error) {
	return result{isScalar: true, scalar: n.val}, nil
}

type refNode struct{ id string }

func (n refNode) evaluate(s scope) (result, error) {
	series, err := s.e.resolve(n.id, s.period)
	if err != nil {
		return result{}, err
	}

	return result{series: series}, nil
}

type negNode struct{ operand node }

func (n negNode) evaluate(s scope) (result, error) {
	v, err := n.operand.evaluate(s)
	if err != nil {
		return result{}, err
	}

	return combine('-', result{isScalar: true}, v), nil
}

type binaryNode struct {
	op          byte
	left, right node
}

func (n binaryNode) evaluate(s scope) (result, error) {
	left, err := n.left.evaluate(s)
	if err != nil {
		return result{}, err
	}

	right, err := n.right.evaluate(s)
	if err != nil {
		return result{}, err
	}

	return combine(n.op, left, right), nil
}

// bandNode is ANOMALY_DETECTION_BAND(input, k). The band is two series, so
// it has no single-series value and evaluates to no data. Evaluator.Band
// reads it instead.
type bandNode struct {
	input string
	k     float64
}

func (bandNode) evaluate(scope) (result, error) {
	return result{series: Series{Timestamps: []time.Time{}, Values: []float64{}}}, nil
}

// collectRefs appends every ID the node reads to ids.
func collectRefs(n node, ids *[]string) {
	switch v := n.(type) {
	case refNode:
		*ids = append(*ids, v.id)
	case bandNode:
		*ids = append(*ids, v.input)
	case negNode:
		collectRefs(v.operand, ids)
	case binaryNode:
		collectRefs(v.left, ids)
		collectRefs(v.right, ids)
	}
}
