package firestore

import (
	"maps"
	"math"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// applyTransforms sets each transformed field of item and returns the results
// in order. item is the document as the update of the same write leaves it, so a
// transform builds on a value that update set and on an earlier transform.
func applyTransforms(item map[string]any, transforms []driver.FirestoreTransform, commit time.Time) []any {
	results := make([]any, 0, len(transforms))

	for i := range transforms {
		t := &transforms[i]
		cur, _ := nestedField(item, t.Path)

		res, ok := transformResult(t, cur, commit)
		if !ok {
			continue
		}

		setNestedField(item, t.Path, res)

		// Array transforms report null as their result.
		if t.Op == driver.FirestoreAppendMissing || t.Op == driver.FirestoreRemoveAll {
			res = nil
		}

		results = append(results, res)
	}

	return results
}

// transformResult computes the new value of a field from its current one,
// reporting false for an unknown transform.
func transformResult(t *driver.FirestoreTransform, cur any, commit time.Time) (any, bool) {
	switch t.Op {
	case driver.FirestoreServerTime:
		return commit, true
	case driver.FirestoreIncrement:
		return increment(cur, t.Operand), true
	case driver.FirestoreMaximum:
		return minMax(cur, t.Operand, true), true
	case driver.FirestoreMinimum:
		return minMax(cur, t.Operand, false), true
	case driver.FirestoreAppendMissing:
		return appendMissing(cur, t.Elements), true
	case driver.FirestoreRemoveAll:
		return removeAll(cur, t.Elements), true
	default:
		return nil, false
	}
}

// increment adds the operand to the current value. An absent or non-numeric
// current value counts as 0. The result is an integer when both are, and a
// double otherwise, like Firestore's.
func increment(cur, operand any) any {
	opI, opF, opIsInt, ok := number(operand)
	if !ok {
		return cur
	}

	curI, curF, curIsInt, ok := number(cur)

	switch {
	case !ok:
		return operand
	case curIsInt && opIsInt:
		return addSaturating(curI, opI)
	default:
		return curF + opF
	}
}

// addSaturating adds two integers, stopping at the largest or smallest one
// instead of wrapping around.
func addSaturating(a, b int64) int64 {
	switch {
	case b > 0 && a > math.MaxInt64-b:
		return math.MaxInt64
	case b < 0 && a < math.MinInt64-b:
		return math.MinInt64
	default:
		return a + b
	}
}

// minMax returns the larger (wantMax) or smaller of the current value and the
// operand. A tie keeps the current value; an absent or non-numeric one yields
// the operand. NaN wins both.
func minMax(cur, operand any, wantMax bool) any {
	_, opF, _, ok := number(operand)
	if !ok {
		return cur
	}

	_, curF, _, ok := number(cur)

	switch {
	case !ok:
		return operand
	case math.IsNaN(curF):
		return cur
	case math.IsNaN(opF):
		return operand
	}

	// Compare does not round integers to doubles.
	if c := firestorevalue.Compare(operand, cur); (wantMax && c > 0) || (!wantMax && c < 0) {
		return operand
	}

	return cur
}

// appendMissing appends each element the current array lacks, comparing by
// value. A current value that is not an array counts as empty.
func appendMissing(cur any, elems []any) any {
	out := arrayCopy(cur)

	for _, e := range elems {
		if !containsValue(out, e) {
			out = append(out, e)
		}
	}

	return out
}

// removeAll drops every element equal to one of elems. A current value that is
// not an array yields an empty one.
func removeAll(cur any, elems []any) any {
	return slices.DeleteFunc(arrayCopy(cur), func(x any) bool { return containsValue(elems, x) })
}

// number returns the integer and double views of a value, whether it is an
// integer, and whether it is a number at all.
func number(x any) (i int64, f float64, isInt, ok bool) {
	switch n := x.(type) {
	case int64:
		return n, float64(n), true, true
	case int:
		return int64(n), float64(n), true, true
	case int32:
		return int64(n), float64(n), true, true
	case float64:
		return int64(n), n, false, true
	default:
		return 0, 0, false, false
	}
}

func arrayCopy(x any) []any {
	a, _ := x.([]any)

	return append(make([]any, 0, len(a)), a...)
}

func containsValue(list []any, v any) bool {
	return slices.ContainsFunc(list, func(x any) bool { return firestorevalue.Compare(x, v) == 0 })
}

// nestedField returns the value at a field path, descending nested maps, and
// whether the whole path is present.
func nestedField(m map[string]any, path []string) (any, bool) {
	var cur any = m

	for _, name := range path {
		node, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		if cur, ok = node[name]; !ok {
			return nil, false
		}
	}

	return cur, true
}

// setNestedField sets the value at a field path. It copies each nested map on
// the way, because the stored document shares them. A missing or non-map value
// on the way becomes a map, as in Firestore.
func setNestedField(m map[string]any, path []string, val any) {
	if len(path) == 1 {
		m[path[0]] = val
		return
	}

	child, _ := m[path[0]].(map[string]any)
	if child = maps.Clone(child); child == nil {
		child = map[string]any{}
	}

	m[path[0]] = child
	setNestedField(child, path[1:], val)
}

// deleteNestedField removes the value at a field path, copying nested maps like
// setNestedField. A path that is not there is left alone.
func deleteNestedField(m map[string]any, path []string) {
	if len(path) == 1 {
		delete(m, path[0])
		return
	}

	child, ok := m[path[0]].(map[string]any)
	if !ok {
		return
	}

	child = maps.Clone(child)
	m[path[0]] = child
	deleteNestedField(child, path[1:])
}
