package costexplorer

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/cost"
)

const matchOptionEquals = "EQUALS"

type linePredicate func(cost.Line) bool

// compileFilter validates a Cost Explorer Expression tree and compiles it into
// a predicate over cost.Line items. A nil filter compiles to a nil predicate
// (matches everything).
func compileFilter(e *expression) (linePredicate, error) {
	if e == nil {
		return nil, nil
	}

	return compileNode(e)
}

func compileNode(e *expression) (linePredicate, error) {
	roots := countRoots(e)
	if roots == 0 {
		return nil, invalid("Expression must specify one of: And, Or, Not, Dimensions, Tags, CostCategories")
	}

	if roots > 1 {
		return nil, invalid(
			"Expression has more than one roots. " +
				"Only one root operator is allowed for each expression: And, Or, Not, Dimensions, Tags, CostCategories",
		)
	}

	switch {
	case e.And != nil:
		return compileLogical(e.And, "And", true)
	case e.Or != nil:
		return compileLogical(e.Or, "Or", false)
	case e.Not != nil:
		return compileNot(e.Not)
	case e.Dimensions != nil:
		return compileDimension(e.Dimensions)
	case e.Tags != nil:
		return nil, invalid("Filter by Tags is not supported by the emulator")
	default:
		return nil, invalid("Filter by CostCategories is not supported by the emulator")
	}
}

func countRoots(e *expression) int {
	count := 0

	if e.And != nil {
		count++
	}

	if e.Or != nil {
		count++
	}

	if e.Not != nil {
		count++
	}

	if e.Dimensions != nil {
		count++
	}

	if e.Tags != nil {
		count++
	}

	if e.CostCategories != nil {
		count++
	}

	return count
}

func compileLogical(exprs []expression, opName string, requireAll bool) (linePredicate, error) {
	// API_Expression.html documents And/Or as "a list of one or more Expression objects".
	if len(exprs) == 0 {
		return nil, invalid("%s expression must contain one or more Expression objects", opName)
	}

	preds := make([]linePredicate, 0, len(exprs))

	for i := range exprs {
		p, err := compileNode(&exprs[i])
		if err != nil {
			return nil, err
		}

		preds = append(preds, p)
	}

	return func(l cost.Line) bool {
		for _, p := range preds {
			if p(l) != requireAll {
				return !requireAll
			}
		}

		return requireAll
	}, nil
}

func compileNot(e *expression) (linePredicate, error) {
	sub, err := compileNode(e)
	if err != nil {
		return nil, err
	}

	return func(l cost.Line) bool {
		return !sub(l)
	}, nil
}

func compileDimension(d *dimensionValue) (linePredicate, error) {
	if d.Key == "" {
		return nil, invalid("Dimensions.Key is required")
	}

	if len(d.Values) == 0 {
		return nil, invalid("Dimensions.Values is required for dimension %q", d.Key)
	}

	for _, opt := range d.MatchOptions {
		if opt != matchOptionEquals {
			return nil, invalid("MatchOption %q is not supported by the emulator; only %s is supported", opt, matchOptionEquals)
		}
	}

	vals := make(map[string]bool, len(d.Values))
	for _, v := range d.Values {
		vals[v] = true
	}

	switch d.Key {
	case dimService:
		return func(l cost.Line) bool {
			return vals[displayName(l.Service)]
		}, nil
	case dimRegion:
		return func(l cost.Line) bool {
			return vals[l.Region]
		}, nil
	default:
		return nil, invalid("Filter dimension %q is not supported by the emulator; supported dimensions are %s, %s",
			d.Key, dimService, dimRegion)
	}
}

// filteredServiceMonthly sums monthly USD costs grouped by portable service for
// inventory lines matching pred (or all lines when pred is nil).
func filteredServiceMonthly(ctx context.Context, inv cost.Inventory, pred linePredicate) (map[string]float64, error) {
	if pred == nil {
		return cost.ServiceMonthly(ctx, inv)
	}

	lines, _, err := cost.Estimate(ctx, inv)
	if err != nil {
		return nil, err
	}

	out := make(map[string]float64, len(lines))

	for i := range lines {
		if pred(lines[i]) {
			out[lines[i].Service] += lines[i].MonthlyUSD
		}
	}

	return out, nil
}
