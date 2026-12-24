package metricmath

import (
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// ExprError is a metric-math expression the service rejects.
type ExprError struct {
	// ID is the Id of the entry whose expression is wrong.
	ID string
	// Detail says what is wrong.
	Detail string
}

func (e *ExprError) Error() string {
	return "Error in expression '" + e.ID + "': " + e.Detail
}

// ValidateOptions selects the extra rules of an alarm or anomaly detector.
type ValidateOptions struct {
	// Alarm rejects SEARCH, and a watched entry that yields several series.
	Alarm bool
	// Detector also rejects METRICS.
	Detector bool
	// ThresholdID is the entry of an alarm that holds the band threshold. It
	// is not the watched entry.
	ThresholdID string
}

// Validate checks every expression of a query list without reading data:
// syntax, function names, argument counts and types, references, and that
// each entry that returns data ends in a time series or an array of them.
// It returns an *ExprError for the first expression that is wrong.
func Validate(queries []driver.MetricDataQuery, opts ValidateOptions) error {
	t := &typer{byID: index(queries), memo: map[string]vtype{}, busy: map[string]bool{}}

	watched := map[string]bool{}
	for _, q := range Watched(queries, opts.ThresholdID) {
		watched[q.ID] = true
	}

	for i := range queries {
		q := &queries[i]
		if q.Expression == "" {
			continue
		}

		if err := validateEntry(t, q, opts, watched); err != nil {
			return err
		}
	}

	return nil
}

func validateEntry(t *typer, q *driver.MetricDataQuery, opts ValidateOptions, watched map[string]bool) error {
	typ, isBand, err := typeOfEntry(t, q, opts)
	if err != nil {
		return &ExprError{ID: q.ID, Detail: detailOf(err)}
	}

	if isBand || !returnsData(q, opts, watched) {
		return nil
	}

	return checkFinalType(q.ID, typ, opts)
}

// typeOfEntry parses and type checks the expression of q. A band is its own
// whole expression and has no type to check.
func typeOfEntry(t *typer, q *driver.MetricDataQuery, opts ValidateOptions) (typ vtype, isBand bool, err error) {
	n, err := parseExpression(q.Expression)
	if err != nil {
		return 0, false, err
	}

	if _, isBand = n.(bandNode); isBand {
		return tArray, true, nil
	}

	if rerr := restrictedFunctions(n, opts); rerr != nil {
		return 0, false, rerr
	}

	typ, err = t.typeOfNode(n)

	return typ, false, err
}

// checkFinalType checks the type an entry that returns data ends in.
func checkFinalType(id string, typ vtype, opts ValidateOptions) error {
	switch {
	case typ == tScalar || typ == tString || typ == tKeyword:
		return &ExprError{ID: id, Detail: "the final result of an expression must be a time series or an array of " +
			"time series, not a " + typ.String()}
	case opts.Alarm && typ == tArray:
		return &ExprError{ID: id, Detail: "an alarm can watch only one time series, " +
			"but this expression returns an array of time series"}
	}

	return nil
}

// returnsData reports whether the entry's final type is checked. Without an
// alarm that is each entry with ReturnData. With one, the watched entry.
func returnsData(q *driver.MetricDataQuery, opts ValidateOptions, watched map[string]bool) bool {
	if opts.Alarm || opts.Detector {
		return watched[q.ID]
	}

	return ReturnsData(q)
}

func restrictedFunctions(n node, opts ValidateOptions) error {
	var err error

	walk(n, func(x node) {
		c, ok := x.(callNode)
		if !ok || err != nil {
			return
		}

		switch {
		case c.name == fnSearch && (opts.Alarm || opts.Detector):
			err = errSearchInAlarm
		case c.name == fnMetrics && opts.Detector:
			err = errMetricsInDetector
		}
	})

	return err
}

var (
	errSearchInAlarm     = errors.New("SEARCH cannot be used in an alarm or an anomaly detector")
	errMetricsInDetector = errors.New("METRICS cannot be used in an anomaly detector")
)

// detailOf strips the package prefix of a parse error.
func detailOf(err error) string {
	msg := err.Error()

	const prefix = "malformed metric math expression: "

	if len(msg) > len(prefix) && msg[:len(prefix)] == prefix {
		return msg[len(prefix):]
	}

	return msg
}

// typer computes the static type of an expression.
type typer struct {
	byID map[string]*driver.MetricDataQuery
	memo map[string]vtype
	busy map[string]bool
}

func (t *typer) typeOfID(id string) (vtype, error) {
	if v, ok := t.memo[id]; ok {
		return v, nil
	}

	q, ok := t.byID[id]
	if !ok {
		return 0, fmt.Errorf("%w: unrecognized metric '%s'", errMathParse, id)
	}

	if t.busy[id] {
		return tSeries, nil // a cycle is reported by Cycle
	}

	t.busy[id] = true
	defer delete(t.busy, id)

	typ := tSeries

	if q.Expression != "" {
		n, err := parseExpression(q.Expression)
		if err != nil {
			return 0, err
		}

		if _, isBand := n.(bandNode); isBand {
			typ = tArray
		} else if typ, err = t.typeOfNode(n); err != nil {
			return 0, err
		}
	}

	t.memo[id] = typ

	return typ, nil
}

func (t *typer) typeOfNode(n node) (vtype, error) {
	switch v := n.(type) {
	case numberNode:
		return tScalar, nil
	case stringNode:
		return tString, nil
	case keywordNode:
		return tKeyword, nil
	case refNode:
		return t.typeOfID(v.id)
	case bandNode:
		return tArray, nil
	case negNode:
		return t.typeOfNode(v.operand)
	case binaryNode:
		return t.typeOfBinary(v)
	case arrayNode:
		return t.typeOfArray(v)
	case callNode:
		return t.typeOfCall(v)
	}

	return 0, fmt.Errorf("%w: unsupported expression", errMathParse)
}

func (t *typer) typeOfBinary(n binaryNode) (vtype, error) {
	l, err := t.typeOfNode(n.left)
	if err != nil {
		return 0, err
	}

	r, err := t.typeOfNode(n.right)
	if err != nil {
		return 0, err
	}

	for _, x := range []vtype{l, r} {
		if !isNumeric(x) {
			return 0, fmt.Errorf("%w: operator %s cannot take a %s", errMathParse, n.op, x)
		}
	}

	return operandType(l, r)
}

func isNumeric(t vtype) bool { return t == tScalar || t == tSeries || t == tArray }

// operandType is the type of a binary operation: an array if either side is
// one, else a series if either side is one, else a scalar.
func operandType(l, r vtype) (vtype, error) {
	switch {
	case l == tArray && r == tArray:
		return 0, errArrayOperands
	case l == tArray || r == tArray:
		return tArray, nil
	case l == tSeries || r == tSeries:
		return tSeries, nil
	}

	return tScalar, nil
}

func (t *typer) typeOfArray(n arrayNode) (vtype, error) {
	for _, el := range n.elems {
		typ, err := t.typeOfNode(el)
		if err != nil {
			return 0, err
		}

		if typ != tSeries && typ != tArray {
			return 0, typeError("an array", "time series", typ)
		}
	}

	return tArray, nil
}

func (t *typer) typeOfCall(n callNode) (vtype, error) {
	spec, ok := lookupFunc(n.name)
	if !ok {
		return 0, fmt.Errorf("%w: unknown function %s", errMathParse, n.name)
	}

	if len(n.args) < spec.minArgs || (spec.maxArgs >= 0 && len(n.args) > spec.maxArgs) {
		return 0, fmt.Errorf("%w: %s takes %s", errMathParse, n.name, argCount(spec))
	}

	types := make([]vtype, len(n.args))

	for i, a := range n.args {
		typ, err := t.typeOfNode(a)
		if err != nil {
			return 0, err
		}

		types[i] = typ
	}

	return spec.sig(t, n.args, types)
}

func argCount(s funcSpec) string {
	switch {
	case s.maxArgs < 0:
		return "any number of arguments"
	case s.minArgs == s.maxArgs:
		return fmt.Sprintf("%d argument(s)", s.minArgs)
	default:
		return fmt.Sprintf("%d to %d arguments", s.minArgs, s.maxArgs)
	}
}
