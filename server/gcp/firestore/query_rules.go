package firestore

import (
	"fmt"
	"slices"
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
	fields    []*fieldFilter
	hasOr     bool
	hasAny    bool // an IN or ARRAY_CONTAINS_ANY filter
	negations int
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

// disjunctions counts the terms of the filter's disjunctive normal form,
// stopping just past the limit.
func disjunctions(f *queryFilter) int {
	switch {
	case f == nil:
		return 1
	case f.FieldFilter != nil:
		return fieldDisjunctions(f.FieldFilter)
	case f.CompositeFilter == nil:
		return 1
	}

	isOr := f.CompositeFilter.Op == compositeOr
	total := 1

	if isOr {
		total = 0
	}

	for i := range f.CompositeFilter.Filters {
		n := disjunctions(&f.CompositeFilter.Filters[i])
		if isOr {
			total += n
		} else {
			total *= n
		}

		total = min(total, maxDisjunctionValues+1)
	}

	return total
}

func fieldDisjunctions(ff *fieldFilter) int {
	if (ff.Op != opIn && ff.Op != opArrayContainsAny) || ff.Value.ArrayValue == nil {
		return 1
	}

	return max(1, min(len(ff.Value.ArrayValue.Values), maxDisjunctionValues+1))
}

// validateQuery rejects the structured queries Firestore refuses.
func validateQuery(q *structuredQuery) *apiError {
	if q.Limit < 0 || q.Offset < 0 {
		return invalidArgument("limit and offset must not be negative")
	}

	maxValues := len(effectiveSortKeys(effectiveOrdering(q).clauses))
	for _, c := range []*queryCursor{q.StartAt, q.EndAt} {
		if c != nil && len(c.Values) > maxValues {
			return invalidArgument("Cursor has too many values.")
		}
	}

	if disjunctions(q.Where) > maxDisjunctionValues {
		return invalidArgument(fmt.Sprintf(
			"Query exceeds the maximum of %d disjunctions in disjunctive normal form.", maxDisjunctionValues))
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
	switch ff.Op {
	case opIn, opArrayContainsAny:
		s.hasAny = true
	case opNotIn:
		s.negations++

		if ff.Value.ArrayValue != nil && len(ff.Value.ArrayValue.Values) > maxNotInValues {
			return invalidArgument(fmt.Sprintf("'NOT_IN' supports up to %d comparison values.", maxNotInValues))
		}
	case opNotEqual:
		s.negations++
	default:
	}

	return nil
}

func validateCombinations(s *filterSummary) *apiError {
	if s.negations > 1 {
		return invalidArgument("Only a single 'NOT_EQUAL' or 'NOT_IN' filter is allowed per query.")
	}

	for _, ff := range s.fields {
		if ff.Op == opNotIn && (s.hasOr || s.hasAny) {
			return invalidArgument("'NOT_IN' cannot be combined with 'IN', 'ARRAY_CONTAINS_ANY' or 'OR'.")
		}
	}

	return nil
}

// validateNameRefs rejects __name__ filter and cursor values that are not
// documents of the queried database.
func validateNameRefs(q *structuredQuery, scope firestorePath) *apiError {
	var s filterSummary

	summarize(q.Where, &s)

	var refs []value

	for _, ff := range s.fields {
		if ff.Field.FieldPath != fieldName {
			continue
		}

		if ff.Value.ArrayValue != nil {
			refs = append(refs, ff.Value.ArrayValue.Values...)
		} else {
			refs = append(refs, ff.Value)
		}
	}

	names := make([]string, 0, len(refs))

	for i := range refs {
		if refs[i].ReferenceValue == nil {
			return invalidArgument("__name__ filter value must be a document reference")
		}

		names = append(names, *refs[i].ReferenceValue)
	}

	return checkNames(scope, append(names, cursorRefs(q)...)...)
}

// cursorRefs returns the references the cursors give for __name__.
func cursorRefs(q *structuredQuery) []string {
	order := effectiveOrdering(q)
	keys := effectiveSortKeys(order.clauses)

	var out []string

	for _, c := range []*queryCursor{q.StartAt, q.EndAt} {
		if c == nil {
			continue
		}

		for i := range c.Values {
			pos := order.position(i, len(c.Values))
			if ref := c.Values[i].ReferenceValue; pos < len(keys) && keys[pos].path == fieldName && ref != nil {
				out = append(out, *ref)
			}
		}
	}

	return out
}

// ordering is the orderBy a query is really sorted by: the client's clauses with
// the inequality filter fields they lack inserted at insertAt.
type ordering struct {
	clauses  []orderByClause
	explicit int // number of clauses the client sent
	insertAt int
	inserted int
}

// effectiveOrdering adds the inequality filter fields the orderBy lacks, in
// field-name order and the last explicit direction, ahead of any explicit
// __name__ (nothing after a unique key could affect the order).
func effectiveOrdering(q *structuredQuery) ordering {
	var s filterSummary

	summarize(q.Where, &s)

	seen := map[string]bool{fieldName: true}
	at := len(q.OrderBy)

	var dir direction

	for i, o := range q.OrderBy {
		seen[o.Field.FieldPath] = true
		dir = o.Direction

		if o.Field.FieldPath == fieldName {
			at = i
		}
	}

	var paths []string

	for _, ff := range s.fields {
		if isInequality(ff.Op) && !seen[ff.Field.FieldPath] {
			seen[ff.Field.FieldPath] = true

			paths = append(paths, ff.Field.FieldPath)
		}
	}

	sort.Strings(paths)

	clauses := slices.Clone(q.OrderBy[:at])
	for _, p := range paths {
		clauses = append(clauses, orderByClause{Field: fieldRef{FieldPath: p}, Direction: dir})
	}

	return ordering{
		clauses:  append(clauses, q.OrderBy[at:]...),
		explicit: len(q.OrderBy),
		insertAt: at,
		inserted: len(paths),
	}
}

func isInequality(op fieldOp) bool {
	name := string(op)

	return op == opNotEqual || op == opNotIn ||
		strings.HasPrefix(name, "LESS_") || strings.HasPrefix(name, "GREATER_")
}

// nameKey encodes a document name so that plain string order compares it
// segment by segment.
func nameKey(rel string) string { return strings.ReplaceAll(rel, "/", "\x01") }

// relativeName is a reference's path below the documents root.
func relativeName(ref string) string {
	if _, rel, ok := strings.Cut(ref, "/"+segDocuments+"/"); ok {
		return rel
	}

	return ref
}

// itemName is a document's sort name: its id, prefixed by the collection path
// for collection-group results.
func itemName(item map[string]any) string {
	id, _ := item[fieldID].(string)
	coll, _ := item[fieldCollPath].(string)

	return joinPath(coll, id)
}

// cursorName turns a __name__ cursor value (a reference) into the same form as
// itemName for item. A bare id names a document in item's own collection.
func cursorName(item map[string]any, v any) string {
	name := relativeName(fmt.Sprintf("%v", v))
	if !strings.Contains(name, "/") {
		coll, _ := item[fieldCollPath].(string)
		name = joinPath(coll, name)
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

// nameFilter rewrites a __name__ filter's reference operands to name keys.
func nameFilter(ff *fieldFilter) *fieldFilter {
	toKey := func(v value) value {
		if v.ReferenceValue == nil {
			return v
		}

		key := nameKey(relativeName(*v.ReferenceValue))

		return value{StringValue: &key}
	}

	out := *ff
	if ff.Value.ArrayValue == nil {
		out.Value = toKey(ff.Value)
		return &out
	}

	members := make([]value, len(ff.Value.ArrayValue.Values))
	for i, v := range ff.Value.ArrayValue.Values {
		members[i] = toKey(v)
	}

	out.Value = value{ArrayValue: &arrayValue{Values: members}}

	return &out
}
