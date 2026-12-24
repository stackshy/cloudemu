package costexplorer

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/cost"
)

const (
	matchOptionEquals        = "EQUALS"
	matchOptionCaseSensitive = "CASE_SENSITIVE"
	matchOptionAbsent        = "ABSENT"

	dimRecordType   = "RECORD_TYPE"
	recordTypeUsage = "Usage"
)

type linePredicate func(cost.Line) bool

// compileFilter validates a Cost Explorer Expression tree and compiles it into
// a predicate over cost.Line items. A nil filter compiles to a nil predicate
// (matches everything).
func compileFilter(e *expression, accountID string) (linePredicate, error) {
	if e == nil {
		return nil, nil
	}

	return compileNode(e, accountID)
}

func compileNode(e *expression, accountID string) (linePredicate, error) {
	roots := countRoots(e)
	if roots == 0 {
		return nil, invalid("Expression must specify one of: And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes")
	}

	if roots > 1 {
		return nil, invalid(
			"Expression has more than one roots. " +
				"Only one root operator is allowed for each expression: " +
				"And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes",
		)
	}

	switch {
	case e.And != nil:
		return compileLogical(e.And, "And", true, accountID)
	case e.Or != nil:
		return compileLogical(e.Or, "Or", false, accountID)
	case e.Not != nil:
		return compileNot(e.Not, accountID)
	case e.Dimensions != nil:
		return compileDimension(e.Dimensions, accountID)
	case e.Tags != nil:
		return compileTags(e.Tags)
	case e.ProductAttributes != nil:
		return nil, invalid("Filter by ProductAttributes is not supported by the emulator")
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

	if e.ProductAttributes != nil {
		count++
	}

	return count
}

func compileLogical(exprs []expression, opName string, requireAll bool, accountID string) (linePredicate, error) {
	// API_Expression.html documents And/Or as "a list of one or more Expression objects".
	if len(exprs) == 0 {
		return nil, invalid("%s expression must contain one or more Expression objects", opName)
	}

	preds := make([]linePredicate, 0, len(exprs))

	for i := range exprs {
		p, err := compileNode(&exprs[i], accountID)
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

func compileNot(e *expression, accountID string) (linePredicate, error) {
	sub, err := compileNode(e, accountID)
	if err != nil {
		return nil, err
	}

	return func(l cost.Line) bool {
		return !sub(l)
	}, nil
}

func compileDimension(d *dimensionValue, accountID string) (linePredicate, error) {
	if d.Key == "" {
		return nil, invalid("Dimensions.Key is required")
	}

	if len(d.Values) == 0 {
		return nil, invalid("Dimensions.Values is required for dimension %q", d.Key)
	}

	// API_GetCostAndUsage.html and API_DimensionValues.html document EQUALS
	// and CASE_SENSITIVE as the valid (and default) MatchOptions for Dimensions.
	for _, opt := range d.MatchOptions {
		if opt != matchOptionEquals && opt != matchOptionCaseSensitive {
			return nil, invalid("MatchOption %q is not supported by the emulator; only %s, %s are supported",
				opt, matchOptionEquals, matchOptionCaseSensitive)
		}
	}

	vals := toStringSet(d.Values)

	switch d.Key {
	case dimService:
		return func(l cost.Line) bool {
			return vals[displayName(l.Service)]
		}, nil
	case dimRegion:
		return func(l cost.Line) bool {
			return vals[l.Region]
		}, nil
	case dimRecordType:
		return func(cost.Line) bool {
			return vals[recordTypeUsage]
		}, nil
	case dimLinkedAccount:
		return func(cost.Line) bool {
			return vals[accountID]
		}, nil
	default:
		return nil, invalid("Filter dimension %q is not supported by the emulator; supported dimensions are %s, %s, %s, %s",
			d.Key, dimService, dimRegion, dimRecordType, dimLinkedAccount)
	}
}

func compileTags(t *tagValues) (linePredicate, error) {
	absent, err := parseTagMatchOptions(t.MatchOptions)
	if err != nil {
		return nil, err
	}

	if absent {
		return compileTagsAbsent(t)
	}

	if t.Key == "" {
		return nil, invalid("Tags.Key is required")
	}

	if len(t.Values) == 0 {
		return nil, invalid("Tags.Values is required for tag %q", t.Key)
	}

	vals := toStringSet(t.Values)

	return func(l cost.Line) bool {
		v, ok := l.Tags[t.Key]

		return ok && vals[v]
	}, nil
}

// parseTagMatchOptions reports whether opts contains ABSENT.
// API_GetCostAndUsage.html documents EQUALS, ABSENT, and CASE_SENSITIVE
// as the valid MatchOptions for Tags (default EQUALS, CASE_SENSITIVE).
func parseTagMatchOptions(opts []string) (absent bool, err error) {
	for _, opt := range opts {
		switch opt {
		case matchOptionEquals, matchOptionCaseSensitive:
		case matchOptionAbsent:
			absent = true
		default:
			return false, invalid("MatchOption %q is not supported for Tags by the emulator; only %s, %s, %s are supported",
				opt, matchOptionEquals, matchOptionAbsent, matchOptionCaseSensitive)
		}
	}

	return absent, nil
}

// compileTagsAbsent matches lines without the tag key, or lines with no tags
// at all when Key is omitted (API_TagValues.html).
func compileTagsAbsent(t *tagValues) (linePredicate, error) {
	if len(t.Values) > 0 {
		return nil, invalid("Tags.Values must be omitted when MatchOptions contains ABSENT")
	}

	if t.Key == "" {
		return func(l cost.Line) bool {
			return len(l.Tags) == 0
		}, nil
	}

	return func(l cost.Line) bool {
		v, ok := l.Tags[t.Key]

		return !ok || v == ""
	}, nil
}

func toStringSet(items []string) map[string]bool {
	vals := make(map[string]bool, len(items))
	for _, v := range items {
		vals[v] = true
	}

	return vals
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
