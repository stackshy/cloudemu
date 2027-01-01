package firestore

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Query limits from the Firestore query documentation.
const (
	maxDisjunctionValues = 30
	maxNotInValues       = 10
)

// Operators that carry limits or ordering rules.
const (
	opIn               = "IN"
	opNotIn            = "NOT_IN"
	opNotEqual         = "NOT_EQUAL"
	opArrayContainsAny = "ARRAY_CONTAINS_ANY"
	opAnd              = "AND"
	opOr               = "OR"
)

// filterSummary is what validation and ordering need to know about a where
// clause.
type filterSummary struct {
	fields    []*driver.FirestoreFilter
	hasOr     bool
	hasAny    bool // an IN or ARRAY_CONTAINS_ANY filter
	negations int
}

func summarize(f *driver.FirestoreFilter, s *filterSummary) {
	switch {
	case f == nil:
	case f.Kind == driver.FirestoreCompare:
		s.fields = append(s.fields, f)
	case f.Kind == driver.FirestoreComposite:
		s.hasOr = s.hasOr || f.Op == opOr

		for i := range f.Filters {
			summarize(&f.Filters[i], s)
		}
	}
}

// disjunctions counts the terms of the filter's disjunctive normal form,
// stopping just past the limit.
func disjunctions(f *driver.FirestoreFilter) int {
	switch {
	case f == nil:
		return 1
	case f.Kind == driver.FirestoreCompare:
		return fieldDisjunctions(f)
	case f.Kind != driver.FirestoreComposite:
		return 1
	}

	isOr := f.Op == opOr
	total := 1

	if isOr {
		total = 0
	}

	for i := range f.Filters {
		n := disjunctions(&f.Filters[i])
		if isOr {
			total += n
		} else {
			total *= n
		}

		total = min(total, maxDisjunctionValues+1)
	}

	return total
}

func fieldDisjunctions(f *driver.FirestoreFilter) int {
	members, ok := f.Value.([]any)
	if !ok || (f.Op != opIn && f.Op != opArrayContainsAny) {
		return 1
	}

	return max(1, min(len(members), maxDisjunctionValues+1))
}

// validateQuery rejects the structured queries Firestore refuses.
func validateQuery(q *driver.FirestoreQuery) error {
	if q.Limit < 0 || q.Offset < 0 {
		return cerrors.New(cerrors.InvalidArgument, "limit and offset must not be negative")
	}

	maxValues := len(effectiveSortKeys(effectiveOrderBy(q)))
	for _, c := range []*driver.FirestoreCursor{q.StartAt, q.EndAt} {
		if c != nil && len(c.Values) > maxValues {
			return cerrors.New(cerrors.InvalidArgument, "Cursor has too many values.")
		}
	}

	if disjunctions(q.Where) > maxDisjunctionValues {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Query exceeds the maximum of %d disjunctions in disjunctive normal form.", maxDisjunctionValues)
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

func validateFieldFilter(ff *driver.FirestoreFilter, s *filterSummary) error {
	switch ff.Op {
	case opIn, opArrayContainsAny:
		s.hasAny = true
	case opNotIn:
		s.negations++

		if members, _ := ff.Value.([]any); len(members) > maxNotInValues {
			return cerrors.Newf(cerrors.InvalidArgument, "'NOT_IN' supports up to %d comparison values.", maxNotInValues)
		}
	case opNotEqual:
		s.negations++
	default:
	}

	return nil
}

func validateCombinations(s *filterSummary) error {
	if s.negations > 1 {
		return cerrors.New(cerrors.InvalidArgument, "Only a single 'NOT_EQUAL' or 'NOT_IN' filter is allowed per query.")
	}

	for _, ff := range s.fields {
		if ff.Op == opNotIn && (s.hasOr || s.hasAny) {
			return cerrors.New(cerrors.InvalidArgument, "'NOT_IN' cannot be combined with 'IN', 'ARRAY_CONTAINS_ANY' or 'OR'.")
		}
	}

	return nil
}

// validateNameRefs rejects __name__ filter and cursor values that are not
// documents of the queried database.
func validateNameRefs(q *driver.FirestoreQuery) error {
	var s filterSummary

	summarize(q.Where, &s)

	var refs []any

	for _, ff := range s.fields {
		if ff.Path != fieldName {
			continue
		}

		if members, ok := ff.Value.([]any); ok {
			refs = append(refs, members...)
		} else {
			refs = append(refs, ff.Value)
		}
	}

	names := make([]string, 0, len(refs))

	for _, v := range refs {
		ref, ok := v.(firestorevalue.Reference)
		if !ok {
			return cerrors.New(cerrors.InvalidArgument, "__name__ filter value must be a document reference")
		}

		names = append(names, string(ref))
	}

	_, err := documentsNamed(q.Project, q.Database, append(names, cursorRefs(q)...)...)

	return err
}

// cursorRefs returns the references the cursors give for __name__.
func cursorRefs(q *driver.FirestoreQuery) []string {
	keys := effectiveSortKeys(effectiveOrderBy(q))

	var out []string

	for _, c := range []*driver.FirestoreCursor{q.StartAt, q.EndAt} {
		if c == nil {
			continue
		}

		for i := range min(len(keys), len(c.Values)) {
			if ref, ok := c.Values[i].(firestorevalue.Reference); ok && keys[i].Path == fieldName {
				out = append(out, string(ref))
			}
		}
	}

	return out
}

// effectiveOrderBy is the client's orderBy or, when there is none, the
// inequality filter fields in field-name order. __name__ is appended by
// effectiveSortKeys, and cursor values map onto the result by position.
//
// Inequality fields are not added to an explicit orderBy: SDK snapshot cursors
// carry values only for the client's clauses and __name__, so doing so would
// misalign them. The only effect is the order among documents with equal
// orderBy values.
func effectiveOrderBy(q *driver.FirestoreQuery) []driver.FirestoreOrder {
	if len(q.OrderBy) > 0 {
		return q.OrderBy
	}

	var s filterSummary

	summarize(q.Where, &s)

	seen := map[string]bool{fieldName: true}

	var paths []string

	for _, ff := range s.fields {
		if isInequality(ff.Op) && !seen[ff.Path] {
			seen[ff.Path] = true

			paths = append(paths, ff.Path)
		}
	}

	sort.Strings(paths)

	out := make([]driver.FirestoreOrder, len(paths))
	for i, p := range paths {
		out[i] = driver.FirestoreOrder{Path: p}
	}

	return out
}

func isInequality(op string) bool {
	return op == opNotEqual || op == opNotIn ||
		strings.HasPrefix(op, "LESS_") || strings.HasPrefix(op, "GREATER_")
}

// nameKey encodes a document name so that plain string order compares it
// segment by segment.
func nameKey(rel string) string { return strings.ReplaceAll(rel, "/", "\x01") }

// relativeName is a reference's path below the documents root.
func relativeName(ref string) string {
	if _, rel, ok := strings.Cut(ref, "/documents/"); ok {
		return rel
	}

	return ref
}

// itemName is a document's sort name: its id, prefixed by the collection path
// for collection-group results.
func itemName(item map[string]any) string {
	id, _ := item[firestorevalue.KeyID].(string)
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

// nameOperand rewrites the references a __name__ filter compares to name keys.
func nameOperand(v any) any {
	switch x := v.(type) {
	case firestorevalue.Reference:
		return nameKey(relativeName(string(x)))
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = nameOperand(x[i])
		}

		return out
	default:
		return v
	}
}

// checkArrays refuses an array directly inside an array anywhere in values.
// Firestore stores no such value and takes none in a query.
func checkArrays(values ...any) error {
	if !slices.ContainsFunc(values, hasNestedArray) {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, driver.FirestoreReasonNestedArray,
		"an array value cannot directly contain another array value")
}

func hasNestedArray(v any) bool {
	switch x := v.(type) {
	case []any:
		return slices.ContainsFunc(x, func(e any) bool {
			_, array := e.([]any)
			return array || hasNestedArray(e)
		})
	case map[string]any:
		for _, e := range x {
			if hasNestedArray(e) {
				return true
			}
		}
	}

	return false
}

func checkWriteArrays(writes []driver.FirestoreWrite) error {
	for i := range writes {
		if err := checkArrays(writes[i].Fields); err != nil {
			return err
		}

		for j := range writes[i].Transforms {
			t := &writes[i].Transforms[j]
			if err := checkArrays(t.Operand, t.Elements); err != nil {
				return err
			}
		}
	}

	return nil
}

func checkQueryArrays(q *driver.FirestoreQuery) error {
	for _, c := range []*driver.FirestoreCursor{q.StartAt, q.EndAt} {
		if c == nil {
			continue
		}

		if err := checkArrays(c.Values...); err != nil {
			return err
		}
	}

	return checkFilterArrays(q.Where)
}

func checkFilterArrays(f *driver.FirestoreFilter) error {
	if f == nil {
		return nil
	}

	values := []any{f.Value}

	// IN and NOT_IN list whole field values, and a field may hold an array.
	if list, ok := f.Value.([]any); ok && (f.Op == opIn || f.Op == opNotIn) {
		values = list
	}

	if err := checkArrays(values...); err != nil {
		return err
	}

	for i := range f.Filters {
		if err := checkFilterArrays(&f.Filters[i]); err != nil {
			return err
		}
	}

	return nil
}
