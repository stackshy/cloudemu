package firestore

import (
	"fmt"
	"sort"
	"strings"
)

// Query limits from the Firestore query documentation.
const (
	maxDisjunctionValues = 30
	maxNotInValues       = 10
)

// Filter operators that carry limits or ordering rules.
const (
	opIn               fieldOp = "IN"
	opNotIn            fieldOp = "NOT_IN"
	opNotEqual         fieldOp = "NOT_EQUAL"
	opArrayContainsAny fieldOp = "ARRAY_CONTAINS_ANY"
)

// filterSummary is what validation and ordering need to know about a where
// clause.
type filterSummary struct {
	fields       []*fieldFilter
	hasOr        bool
	negations    int
	disjunctions int
}

func summarize(f *queryFilter, s *filterSummary) {
	switch {
	case f == nil:
	case f.FieldFilter != nil:
		s.fields = append(s.fields, f.FieldFilter)
	case f.CompositeFilter != nil:
		s.hasOr = s.hasOr || f.CompositeFilter.Op == compositeOr

		for i := range f.CompositeFilter.Filters {
			summarize(&f.CompositeFilter.Filters[i], s)
		}
	}
}

// validateQuery rejects the structured queries Firestore refuses.
func validateQuery(q *structuredQuery) *apiError {
	if q.Limit < 0 || q.Offset < 0 {
		return invalidArgument("limit and offset must not be negative")
	}

	// __name__ is always an implicit final ordering, hence the extra value.
	maxValues := len(effectiveOrderBy(q)) + 1
	for _, c := range []*queryCursor{q.StartAt, q.EndAt} {
		if c != nil && len(c.Values) > maxValues {
			return invalidArgument("Cursor has too many values.")
		}
	}

	var s filterSummary

	summarize(q.Where, &s)

	for _, ff := range s.fields {
		if err := validateFieldFilter(ff, &s); err != nil {
			return err
		}
	}

	return validateCombinations(&s)
}

func validateFieldFilter(ff *fieldFilter, s *filterSummary) *apiError {
	n := 0
	if ff.Value.ArrayValue != nil {
		n = len(ff.Value.ArrayValue.Values)
	}

	switch ff.Op {
	case opIn, opArrayContainsAny:
		s.disjunctions++

		if n > maxDisjunctionValues {
			return invalidArgument(fmt.Sprintf("'%s' supports up to %d comparison values.", ff.Op, maxDisjunctionValues))
		}
	case opNotIn:
		s.negations++

		if n > maxNotInValues {
			return invalidArgument(fmt.Sprintf("'NOT_IN' supports up to %d comparison values.", maxNotInValues))
		}
	case opNotEqual:
		s.negations++
	}

	return nil
}

func validateCombinations(s *filterSummary) *apiError {
	if s.negations > 1 {
		return invalidArgument("Only a single 'NOT_EQUAL' or 'NOT_IN' filter is allowed per query.")
	}

	for _, ff := range s.fields {
		if ff.Op == opNotIn && (s.hasOr || s.disjunctions > 0) {
			return invalidArgument("'NOT_IN' cannot be combined with 'IN', 'ARRAY_CONTAINS_ANY' or 'OR'.")
		}
	}

	return nil
}

// effectiveOrderBy is the explicit orderBy, or, when there is none, the
// inequality filter fields in field-name order, as Firestore orders them.
func effectiveOrderBy(q *structuredQuery) []orderByClause {
	if len(q.OrderBy) > 0 {
		return q.OrderBy
	}

	var s filterSummary

	summarize(q.Where, &s)

	seen := map[string]bool{fieldName: true}

	var paths []string

	for _, ff := range s.fields {
		if isInequality(ff.Op) && !seen[ff.Field.FieldPath] {
			seen[ff.Field.FieldPath] = true

			paths = append(paths, ff.Field.FieldPath)
		}
	}

	// Under an OR a matching document need not carry every filtered field, so
	// no field ordering is implied there.
	if s.hasOr {
		return nil
	}

	sort.Strings(paths)

	out := make([]orderByClause, len(paths))
	for i, p := range paths {
		out[i] = orderByClause{Field: fieldRef{FieldPath: p}}
	}

	return out
}

func isInequality(op fieldOp) bool {
	switch op {
	case "LESS_THAN", "LESS_THAN_OR_EQUAL", "GREATER_THAN", "GREATER_THAN_OR_EQUAL", opNotEqual, opNotIn:
		return true
	default:
		return false
	}
}

// itemName is a document's sort name: its id, prefixed by the collection path
// for collection-group results.
func itemName(item map[string]any) string {
	id, _ := item[fieldID].(string)
	coll, _ := item[fieldCollPath].(string)

	return joinPath(coll, id)
}

// cursorName turns a __name__ cursor value (a reference) into the same form as
// itemName for item.
func cursorName(item map[string]any, v any) string {
	name := fmt.Sprintf("%v", v)
	if _, rel, ok := strings.Cut(name, "/"+segDocuments+"/"); ok {
		name = rel
	}

	if _, grouped := item[fieldCollPath]; !grouped {
		name = lastPathSegment(name)
	}

	return name
}

// compareNames orders document names segment by segment.
func compareNames(a, b string) int {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")

	for i := 0; i < len(as) && i < len(bs); i++ {
		if c := strings.Compare(as[i], bs[i]); c != 0 {
			return c
		}
	}

	return len(as) - len(bs)
}

// nameFilter rewrites a __name__ filter's reference operands to document ids.
func nameFilter(ff *fieldFilter) *fieldFilter {
	toID := func(v value) value {
		if v.ReferenceValue == nil {
			return v
		}

		id := lastPathSegment(*v.ReferenceValue)

		return value{StringValue: &id}
	}

	out := *ff
	if ff.Value.ArrayValue == nil {
		out.Value = toID(ff.Value)
		return &out
	}

	members := make([]value, len(ff.Value.ArrayValue.Values))
	for i, v := range ff.Value.ArrayValue.Values {
		members[i] = toID(v)
	}

	out.Value = value{ArrayValue: &arrayValue{Values: members}}

	return &out
}
