package cost

import cerrors "github.com/stackshy/cloudemu/v2/errors"

const (
	matchOptionEquals        = "EQUALS"
	matchOptionCaseSensitive = "CASE_SENSITIVE"
	matchOptionAbsent        = "ABSENT"

	filterDimService       = "SERVICE"
	filterDimRegion        = "REGION"
	filterDimRecordType    = "RECORD_TYPE"
	filterDimLinkedAccount = "LINKED_ACCOUNT"

	recordTypeUsage = "Usage"
)

// Expression is a Cost Explorer filter tree. Exactly one member must be set at
// each level; a nil And or Or is unset, an empty one is set but invalid.
type Expression struct {
	And        []Expression
	Or         []Expression
	Not        *Expression
	Dimensions *FilterValues
	Tags       *FilterValues

	// CostCategories and ProductAttributes report that the member was given.
	// Neither can be evaluated over a Line, so both are refused.
	CostCategories    bool
	ProductAttributes bool
}

// FilterValues selects lines by the values of one dimension or tag key.
type FilterValues struct {
	Key          string
	Values       []string
	MatchOptions []string
}

// FilterScope is what a filter needs to know beyond the line itself.
type FilterScope struct {
	// AccountID is the account every line belongs to (LINKED_ACCOUNT).
	AccountID string
	// ServiceName returns the name the SERVICE dimension uses for a Line's
	// portable service. Nil compares the portable service itself.
	ServiceName func(service string) string
}

// LinePredicate reports whether a line is selected.
type LinePredicate func(*Line) bool

// CompileFilter validates a filter tree and compiles it into a predicate over
// Line items. A nil filter compiles to a nil predicate (matches everything). A
// malformed or unsupported filter returns an InvalidArgument error.
func CompileFilter(e *Expression, scope FilterScope) (LinePredicate, error) {
	if e == nil {
		return nil, nil
	}

	return compileNode(e, &scope)
}

func compileNode(e *Expression, scope *FilterScope) (LinePredicate, error) {
	roots := countRoots(e)
	if roots == 0 {
		return nil, invalidFilter("Expression must specify one of: And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes")
	}

	if roots > 1 {
		return nil, invalidFilter(
			"Expression has more than one roots. " +
				"Only one root operator is allowed for each expression: " +
				"And, Or, Not, Dimensions, Tags, CostCategories, ProductAttributes",
		)
	}

	switch {
	case e.And != nil:
		return compileLogical(e.And, "And", true, scope)
	case e.Or != nil:
		return compileLogical(e.Or, "Or", false, scope)
	case e.Not != nil:
		return compileNot(e.Not, scope)
	case e.Dimensions != nil:
		return compileDimension(e.Dimensions, scope)
	case e.Tags != nil:
		return compileTags(e.Tags)
	case e.ProductAttributes:
		return nil, invalidFilter("Filter by ProductAttributes is not supported by the emulator")
	default:
		return nil, invalidFilter("Filter by CostCategories is not supported by the emulator")
	}
}

func countRoots(e *Expression) int {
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

	if e.CostCategories {
		count++
	}

	if e.ProductAttributes {
		count++
	}

	return count
}

func compileLogical(exprs []Expression, opName string, requireAll bool, scope *FilterScope) (LinePredicate, error) {
	// API_Expression.html documents And/Or as "a list of one or more Expression objects".
	if len(exprs) == 0 {
		return nil, invalidFilter("%s expression must contain one or more Expression objects", opName)
	}

	preds := make([]LinePredicate, 0, len(exprs))

	for i := range exprs {
		p, err := compileNode(&exprs[i], scope)
		if err != nil {
			return nil, err
		}

		preds = append(preds, p)
	}

	return func(l *Line) bool {
		for _, p := range preds {
			if p(l) != requireAll {
				return !requireAll
			}
		}

		return requireAll
	}, nil
}

func compileNot(e *Expression, scope *FilterScope) (LinePredicate, error) {
	sub, err := compileNode(e, scope)
	if err != nil {
		return nil, err
	}

	return func(l *Line) bool {
		return !sub(l)
	}, nil
}

func compileDimension(d *FilterValues, scope *FilterScope) (LinePredicate, error) {
	if d.Key == "" {
		return nil, invalidFilter("Dimensions.Key is required")
	}

	if len(d.Values) == 0 {
		return nil, invalidFilter("Dimensions.Values is required for dimension %q", d.Key)
	}

	// API_GetCostAndUsage.html and API_DimensionValues.html document EQUALS
	// and CASE_SENSITIVE as the valid (and default) MatchOptions for Dimensions.
	for _, opt := range d.MatchOptions {
		if opt != matchOptionEquals && opt != matchOptionCaseSensitive {
			return nil, invalidFilter("MatchOption %q is not supported by the emulator; only %s, %s are supported",
				opt, matchOptionEquals, matchOptionCaseSensitive)
		}
	}

	vals := toStringSet(d.Values)

	switch d.Key {
	case filterDimService:
		return func(l *Line) bool {
			return vals[scope.serviceName(l.Service)]
		}, nil
	case filterDimRegion:
		return func(l *Line) bool {
			return vals[l.Region]
		}, nil
	case filterDimRecordType:
		return func(*Line) bool {
			return vals[recordTypeUsage]
		}, nil
	case filterDimLinkedAccount:
		return func(*Line) bool {
			return vals[scope.AccountID]
		}, nil
	default:
		return nil, invalidFilter("Filter dimension %q is not supported by the emulator; supported dimensions are %s, %s, %s, %s",
			d.Key, filterDimService, filterDimRegion, filterDimRecordType, filterDimLinkedAccount)
	}
}

func compileTags(t *FilterValues) (LinePredicate, error) {
	absent, err := parseTagMatchOptions(t.MatchOptions)
	if err != nil {
		return nil, err
	}

	if absent {
		return compileTagsAbsent(t)
	}

	if t.Key == "" {
		return nil, invalidFilter("Tags.Key is required")
	}

	if len(t.Values) == 0 {
		return nil, invalidFilter("Tags.Values is required for tag %q", t.Key)
	}

	vals := toStringSet(t.Values)

	return func(l *Line) bool {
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
			return false, invalidFilter("MatchOption %q is not supported for Tags by the emulator; only %s, %s, %s are supported",
				opt, matchOptionEquals, matchOptionAbsent, matchOptionCaseSensitive)
		}
	}

	return absent, nil
}

// compileTagsAbsent matches lines without the tag key, or lines with no tags
// at all when Key is omitted (API_TagValues.html).
func compileTagsAbsent(t *FilterValues) (LinePredicate, error) {
	if len(t.Values) > 0 {
		return nil, invalidFilter("Tags.Values must be omitted when MatchOptions contains ABSENT")
	}

	if t.Key == "" {
		return func(l *Line) bool {
			return len(l.Tags) == 0
		}, nil
	}

	return func(l *Line) bool {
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

func (s *FilterScope) serviceName(service string) string {
	if s.ServiceName == nil {
		return service
	}

	return s.ServiceName(service)
}

func invalidFilter(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}
