package metricmath

import (
	"fmt"
	"math"
	"time"
)

var errArrayOperands = fmt.Errorf("%w: an operator cannot take two arrays of time series", errMathParse)

// scope is what a node evaluates against: the evaluator that resolves IDs
// and the period to read them at.
type scope struct {
	e      *Evaluator
	period int
	// hint is the period of the entry being evaluated, used when period is 0.
	hint int
}

// node is a parsed expression node.
type node interface {
	evaluate(s scope) (result, error)
}

type numberNode struct{ val float64 }

func (n numberNode) evaluate(scope) (result, error) { return scalarResult(n.val), nil }

type stringNode struct{ val string }

func (n stringNode) evaluate(scope) (result, error) { return result{kind: tString, str: n.val}, nil }

// keywordNode is a bare function argument such as REPEAT or DESC.
type keywordNode struct{ name string }

func (n keywordNode) evaluate(scope) (result, error) { return result{kind: tKeyword, str: n.name}, nil }

type refNode struct{ id string }

func (n refNode) evaluate(s scope) (result, error) { return s.e.resolve(n.id, s.period) }

type negNode struct{ operand node }

func (n negNode) evaluate(s scope) (result, error) {
	v, err := n.operand.evaluate(s)
	if err != nil {
		return result{}, err
	}

	return combine("-", scalarResult(0), v)
}

type binaryNode struct {
	op          string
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

	return combine(n.op, left, right)
}

// arrayNode is [a, b, ...]. Its elements may be series or arrays, and the
// result is one flat array.
type arrayNode struct{ elems []node }

func (n arrayNode) evaluate(s scope) (result, error) {
	var items []LabeledSeries

	elems := make([]result, 0, len(n.elems))

	for _, el := range n.elems {
		r, err := el.evaluate(s)
		if err != nil {
			return result{}, err
		}

		elems = append(elems, r)
		items = append(items, r.asItems()...)
	}

	return arrayResult(items).withPeriod(commonPeriod(elems...)), nil
}

// callNode is a function call.
type callNode struct {
	name string
	args []node
}

func (n callNode) evaluate(s scope) (result, error) {
	spec, ok := lookupFunc(n.name)
	if !ok {
		return result{}, fmt.Errorf("%w: unknown function %s", errMathParse, n.name)
	}

	return spec.eval(s, n.args)
}

// bandNode is ANOMALY_DETECTION_BAND(input, k). The band is two series, so
// it has no single-series value and evaluates to no data. Evaluator.Band
// reads it instead.
type bandNode struct {
	input string
	k     float64
}

func (bandNode) evaluate(scope) (result, error) { return seriesResult(emptySeries()), nil }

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
	case arrayNode:
		for _, el := range v.elems {
			collectRefs(el, ids)
		}
	case callNode:
		for _, a := range v.args {
			collectRefs(a, ids)
		}
	}
}

// walk calls f on the node and everything below it.
func walk(n node, f func(node)) {
	f(n)

	switch v := n.(type) {
	case negNode:
		walk(v.operand, f)
	case binaryNode:
		walk(v.left, f)
		walk(v.right, f)
	case arrayNode:
		for _, el := range v.elems {
			walk(el, f)
		}
	case callNode:
		for _, a := range v.args {
			walk(a, f)
		}
	}
}

// maxDurationSeconds is the longest period, in seconds, a time.Duration holds.
const maxDurationSeconds = int64(math.MaxInt64 / time.Second)

// secondsOf converts a period in seconds to a duration. A period too long for
// a Duration gives the longest one, so a grid step never wraps to zero or a
// negative value.
func secondsOf(period int) time.Duration {
	if int64(period) > maxDurationSeconds {
		return time.Duration(maxDurationSeconds) * time.Second
	}

	return time.Duration(period) * time.Second
}
