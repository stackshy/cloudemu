package firestore

import (
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

const (
	// fieldName is the path that stands for a document's name.
	fieldName = "__name__"
	// fieldCollPath and fieldNameKey are set on the copies a query works on:
	// the collection of a document, and its name in the form __name__ filters
	// compare against.
	fieldCollPath = "\x00collPath"
	fieldNameKey  = "\x00nameKey"
)

// shapeResults applies the non-WHERE parts of a StructuredQuery to the matched
// documents in order: ORDER BY, startAt/endAt cursors, offset, limit, then the
// select projection.
func shapeResults(items []map[string]any, q *driver.FirestoreQuery) []map[string]any {
	orderBy := effectiveOrderBy(q)
	keys := effectiveSortKeys(orderBy)

	// Only an ordering the client asked for excludes documents lacking a field;
	// an inequality filter already requires its own.
	items = filterOrderByPresent(items, q.OrderBy)

	applyOrderBy(items, keys)

	items = applyCursor(items, keys, q.StartAt, true)
	items = applyCursor(items, keys, q.EndAt, false)
	items = applyOffsetLimit(items, q.Offset, q.Limit)

	return applySelect(items, q.Select)
}

// effectiveSortKeys returns the ORDER BY terms plus the implicit __name__
// tiebreaker Firestore appends (inheriting the last term's direction). When no
// ORDER BY is given the result is a single ascending __name__ key, which
// matches the store's default document-id order.
func effectiveSortKeys(orderBy []driver.FirestoreOrder) []driver.FirestoreOrder {
	keys := make([]driver.FirestoreOrder, 0, len(orderBy)+1)
	hasName := false

	for _, ob := range orderBy {
		keys = append(keys, ob)

		if ob.Path == fieldName {
			hasName = true
		}
	}

	if !hasName {
		desc := false
		if len(orderBy) > 0 {
			desc = orderBy[len(orderBy)-1].Descending
		}

		keys = append(keys, driver.FirestoreOrder{Path: fieldName, Descending: desc})
	}

	return keys
}

// filterOrderByPresent drops documents that lack any explicit orderBy field.
// Firestore only returns documents that have a value for every ordered field
// (the implicit __name__ tiebreaker is always present and never filters), so a
// document missing an ordered field is excluded rather than sorted first.
func filterOrderByPresent(items []map[string]any, orderBy []driver.FirestoreOrder) []map[string]any {
	if len(orderBy) == 0 {
		return items
	}

	out := make([]map[string]any, 0, len(items))

	for _, item := range items {
		if orderByFieldsPresent(item, orderBy) {
			out = append(out, item)
		}
	}

	return out
}

// orderByFieldsPresent reports whether item has a value for every explicit
// orderBy field path (the __name__ pseudo-field is always considered present).
func orderByFieldsPresent(item map[string]any, orderBy []driver.FirestoreOrder) bool {
	for _, ob := range orderBy {
		if ob.Path == fieldName {
			continue
		}

		if !fieldPresent(item, ob.Path) {
			return false
		}
	}

	return true
}

// fieldPresent reports whether the dotted field path exists in item, walking
// nested maps. Unlike resolveField it distinguishes an absent field from one
// explicitly set to null: a present-but-null field is present.
func fieldPresent(item map[string]any, path string) bool {
	if path == fieldName {
		return true
	}

	cur := item

	segs := strings.Split(path, ".")
	for i, seg := range segs {
		v, ok := cur[seg]
		if !ok {
			return false
		}

		if i == len(segs)-1 {
			return true
		}

		next, ok := v.(map[string]any)
		if !ok {
			return false
		}

		cur = next
	}

	return true
}

func applyOrderBy(items []map[string]any, keys []driver.FirestoreOrder) {
	sort.SliceStable(items, func(i, j int) bool {
		return compareByKeys(items[i], items[j], keys) < 0
	})
}

func compareByKeys(a, b map[string]any, keys []driver.FirestoreOrder) int {
	for _, k := range keys {
		var c int
		if k.Path == fieldName {
			c = compareNames(itemName(a), itemName(b))
		} else {
			c = firestorevalue.Compare(resolveField(a, k.Path), resolveField(b, k.Path))
		}

		if k.Descending {
			c = -c
		}

		if c != 0 {
			return c
		}
	}

	return 0
}

// applyCursor keeps the documents on the requested side of a startAt/endAt
// boundary. isStart distinguishes startAt (lower bound) from endAt (upper).
func applyCursor(items []map[string]any, keys []driver.FirestoreOrder, cur *driver.FirestoreCursor, isStart bool) []map[string]any {
	if cur == nil {
		return items
	}

	out := make([]map[string]any, 0, len(items))

	for _, item := range items {
		if cursorKeeps(compareToCursor(item, keys, cur.Values), cur.Before, isStart) {
			out = append(out, item)
		}
	}

	return out
}

// compareToCursor compares a document's sort tuple against the cursor values,
// over as many positions as the cursor supplies.
func compareToCursor(item map[string]any, keys []driver.FirestoreOrder, vals []any) int {
	n := min(len(keys), len(vals))

	for i := range n {
		var c int
		if keys[i].Path == fieldName {
			c = compareNames(itemName(item), cursorName(item, vals[i]))
		} else {
			c = firestorevalue.Compare(resolveField(item, keys[i].Path), vals[i])
		}

		if keys[i].Descending {
			c = -c
		}

		if c != 0 {
			return c
		}
	}

	return 0
}

// cursorKeeps applies the four boundary cases: startAt/before=true keeps k>=c
// (StartAt), startAt/before=false keeps k>c (StartAfter), endAt/before=true
// keeps k<c (EndBefore), endAt/before=false keeps k<=c (EndAt).
func cursorKeeps(c int, before, isStart bool) bool {
	switch {
	case isStart && before:
		return c >= 0
	case isStart:
		return c > 0
	case before:
		return c < 0
	default:
		return c <= 0
	}
}

func applyOffsetLimit(items []map[string]any, offset, limit int) []map[string]any {
	if offset > 0 {
		if offset >= len(items) {
			return nil
		}

		items = items[offset:]
	}

	if limit > 0 && limit < len(items) {
		items = items[:limit]
	}

	return items
}

// applySelect projects each document to the selected field paths, always
// retaining the document id (its name). An absent or empty select returns the
// documents unchanged.
func applySelect(items []map[string]any, sel []string) []map[string]any {
	if len(sel) == 0 {
		return items
	}

	paths := make([]*expr.PathOperand, 0, len(sel))

	for _, f := range sel {
		if f == fieldName {
			continue // the name is always retained below
		}

		paths = append(paths, fieldPathToOperand(f))
	}

	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, selectDoc(item, paths))
	}

	return out
}

func selectDoc(item map[string]any, paths []*expr.PathOperand) map[string]any {
	var projected map[string]any
	if len(paths) == 0 {
		projected = map[string]any{}
	} else {
		projected = expr.Project(item, paths)
	}

	if id, ok := item[firestorevalue.KeyID]; ok {
		projected[firestorevalue.KeyID] = id
	}

	// Carry the reserved commit-timestamp keys through the projection so a
	// selected document still reports stable createTime/updateTime. fieldCollPath
	// (set only during a collection-group query) rides along so the projected
	// document still knows its owning collection path.
	for _, k := range []string{firestorevalue.KeyCreateTime, firestorevalue.KeyUpdateTime, fieldCollPath} {
		if v, ok := item[k]; ok {
			projected[k] = v
		}
	}

	return projected
}

// resolveField resolves a document field path (including the special __name__)
// to its value, walking nested maps. A missing path yields nil.
func resolveField(item map[string]any, path string) any {
	if path == fieldName {
		return item[firestorevalue.KeyID]
	}

	var cur any = item

	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}

		cur = m[seg]
	}

	return cur
}
