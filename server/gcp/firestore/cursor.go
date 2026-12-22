package firestore

import (
	"context"
	"slices"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// docLookup returns the stored document a __name__ cursor value names.
type docLookup func(ref string) (map[string]any, bool)

func (h *Handler) docLookup(ctx context.Context) docLookup {
	return func(ref string) (map[string]any, bool) {
		p, id, err := splitDocumentName(ref)
		if err != nil {
			return nil, false
		}

		item, err := h.db.GetItem(ctx, p.tableKey(), map[string]any{fieldID: id})

		return item, err == nil
	}
}

// cursorValue is a cursor's bound for one sort key.
type cursorValue struct {
	key int // index into the effective sort keys
	val any
}

// position maps the i-th of n cursor values to its sort key. Values line up with
// the orderBy the client sent; only a cursor carrying more values than that is
// read against the full effective ordering.
func (o *ordering) position(i, n int) int {
	if n > o.explicit || i < o.insertAt {
		return i
	}

	return i + o.inserted
}

// resolveCursor aligns a cursor's values with the sort keys. A client that names
// __name__ does not know about the fields implicitly ordered ahead of it (the Go
// SDK builds snapshot cursors that way), so their values are read from the
// document the cursor points at.
func resolveCursor(cur *queryCursor, o *ordering, keys []sortKey, lookup docLookup) []cursorValue {
	n := min(len(cur.Values), len(keys))
	out := make([]cursorValue, 0, n+o.inserted)

	var ref string

	for i := range n {
		pos := o.position(i, len(cur.Values))
		if pos >= len(keys) {
			break
		}

		if v := cur.Values[i].ReferenceValue; keys[pos].path == fieldName && v != nil && i >= o.insertAt {
			ref = *v
		}

		out = append(out, cursorValue{key: pos, val: firestoreValueToGo(cur.Values[i])})
	}

	if ref == "" || len(cur.Values) > o.explicit || o.inserted == 0 {
		return out
	}

	return fillImplicit(out, o, keys, ref, lookup)
}

// fillImplicit adds the bounds of the implicitly ordered fields, read from the
// referenced document.
func fillImplicit(out []cursorValue, o *ordering, keys []sortKey, ref string, lookup docLookup) []cursorValue {
	doc, ok := lookup(ref)
	if !ok {
		return out // a deleted document: compare by the values given
	}

	for k := o.insertAt; k < o.insertAt+o.inserted; k++ {
		out = append(out, cursorValue{key: k, val: resolveField(doc, keys[k].path)})
	}

	slices.SortFunc(out, func(a, b cursorValue) int { return a.key - b.key })

	return out
}

// applyCursor keeps the documents on the requested side of a startAt/endAt
// boundary. isStart distinguishes startAt (lower bound) from endAt (upper).
func applyCursor(items []map[string]any, keys []sortKey, vals []cursorValue, before, isStart bool) []map[string]any {
	out := make([]map[string]any, 0, len(items))

	for _, item := range items {
		if cursorKeeps(compareToCursor(item, keys, vals), before, isStart) {
			out = append(out, item)
		}
	}

	return out
}

// compareToCursor compares a document's sort tuple against the cursor values,
// over the keys the cursor supplies.
func compareToCursor(item map[string]any, keys []sortKey, vals []cursorValue) int {
	for _, v := range vals {
		k := keys[v.key]

		var c int
		if k.path == fieldName {
			c = compareNames(itemName(item), cursorName(item, v.val))
		} else {
			c = dbdriver.CompareValues(resolveField(item, k.path), v.val)
		}

		if k.desc {
			c = -c
		}

		if c != 0 {
			return c
		}
	}

	return 0
}
