package searchengine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// Special sort fields.
const (
	sortScore = "_score"
	sortDoc   = "_doc"

	orderAsc  = "asc"
	orderDesc = "desc"

	missingLast  = "_last"
	missingFirst = "_first"
)

// sortKey is one element of a sort.
type sortKey struct {
	field        string
	desc         bool
	missingFirst bool
	mode         string
	unmappedType string
	// wide compares numbers as floats: the hits hold both kinds of number.
	wide bool
}

// parseSort reads the "sort" of a search body.
func parseSort(raw json.RawMessage) ([]sortKey, error) {
	var list []json.RawMessage
	if !bytes.HasPrefix(raw, []byte("[")) {
		list = []json.RawMessage{raw}
	} else if err := json.Unmarshal(raw, &list); err != nil {
		return nil, parsing("Failed to parse the sort: %s", err)
	}

	out := make([]sortKey, 0, len(list))

	for _, el := range list {
		keys, err := parseSortElement(el)
		if err != nil {
			return nil, err
		}

		out = append(out, keys...)
	}

	return out, nil
}

// parseSortElement reads a field name, or an object whose members are sort keys
// in the order they are written.
func parseSortElement(raw json.RawMessage) ([]sortKey, error) {
	var name string

	switch {
	case bytes.HasPrefix(raw, []byte(`"`)):
		err := json.Unmarshal(raw, &name)

		return []sortKey{newSortKey(name)}, err
	case !bytes.HasPrefix(raw, []byte("{")):
		return nil, illegal("malformed sort format, within the sort array, an object, or an actual string are allowed")
	}

	members, err := decodeMembers(raw)
	if err != nil {
		return nil, parsing("Failed to parse the sort: %s", err)
	}

	out := make([]sortKey, 0, len(members))

	for _, m := range members {
		k, err := parseSortField(m.name, m.value)
		if err != nil {
			return nil, err
		}

		out = append(out, k)
	}

	return out, nil
}

// newSortKey applies the default order: descending for the score only.
func newSortKey(name string) sortKey { return sortKey{field: name, desc: name == sortScore} }

func parseSortField(name string, spec any) (sortKey, error) {
	k := newSortKey(name)

	opts, ok := spec.(map[string]any)
	if !ok {
		opts = map[string]any{keyOrder: spec}
	}

	if name == "_geo_distance" || name == "_script" {
		return k, driver.Unsupported("the sort [%s]", name)
	}

	for opt, v := range opts {
		if err := k.option(opt, scalarString(v)); err != nil {
			return k, err
		}
	}

	return k, nil
}

func (k *sortKey) option(opt, s string) error {
	switch opt {
	case keyOrder:
		return k.order(strings.ToLower(s))
	case "missing":
		if s != missingLast && s != missingFirst {
			return driver.Unsupported("the sort option [missing: %s]", s)
		}

		k.missingFirst = s == missingFirst
	case "mode":
		if s != "min" && s != modeMax {
			return driver.Unsupported("the sort mode [%s]", s)
		}

		k.mode = s
	case "unmapped_type":
		k.unmappedType = s
	default:
		return driver.Unsupported("the sort option [%s]", opt)
	}

	return nil
}

func (k *sortKey) order(s string) error {
	if s != orderAsc && s != orderDesc {
		return illegal("No enum constant org.opensearch.search.sort.SortOrder.%s", strings.ToUpper(s))
	}

	k.desc = s == orderDesc

	return nil
}

// sortValue is the value of one document for one sort key.
type sortValue struct {
	missing bool
	isText  bool
	text    string
	num     number
}

func (v sortValue) json() any {
	switch {
	case v.missing:
		return nil
	case v.isText:
		return v.text
	default:
		return v.num.json()
	}
}

// boundSort is a sort key resolved against one index's mapping.
type boundSort struct {
	key     sortKey
	kind    string // the unmapped_type when the index has no such field
	formats string
}

func (x *Index) bindSort(keys []sortKey) ([]boundSort, error) {
	out := make([]boundSort, 0, len(keys))

	for _, k := range keys {
		if k.field == sortScore || k.field == sortDoc {
			out = append(out, boundSort{key: k})

			continue
		}

		f := x.Schema.fields[k.field]

		switch {
		case k.field == fieldID:
			return nil, driver.Unsupported("a sort on [%s]", fieldID)
		case f == nil && k.unmappedType == "":
			return nil, x.shardError("No mapping found for [%s] in order to sort on", k.field)
		case f == nil:
			out = append(out, boundSort{key: k, kind: k.unmappedType, formats: defaultDateFormat})

			continue
		}

		if err := x.sortable(f); err != nil {
			return nil, err
		}

		out = append(out, boundSort{key: k, kind: f.kind, formats: f.formats})
	}

	return out, nil
}

// sortable refuses a sort on a field without sortable values.
func (x *Index) sortable(f *field) error {
	switch {
	case f.unsupported != "":
		return driver.Unsupported("a sort on the field [%s]: %s", f.name, f.unsupported)
	case f.noDocValues && f.kind != kindText:
		return x.shardFailure(typeIllegalArgument, "Can't load fielddata on [%s] because fielddata is unsupported on fields of "+
			"type [%s]. Use doc values instead.", f.name, f.kind)
	case f.kind == kindText && !f.fielddata:
		return x.shardFailure(typeIllegalArgument,
			"Text fields are not optimized for operations that require per-document field data like aggregations "+
				"and sorting, so these operations are disabled by default. Please use a keyword field instead. Alternatively, set "+
				"fielddata=true on [%s] in order to load field data by uninverting the inverted index. Note that this can use "+
				"significant memory.", f.name)
	default:
		return nil
	}
}

// value picks a document's sort value: the smallest of an array when ascending
// and the largest when descending, unless mode says otherwise.
func (b *boundSort) value(h *scored) sortValue {
	switch b.key.field {
	case sortScore:
		return sortValue{num: number{f: h.score}}
	case sortDoc:
		return sortValue{num: intNumber(h.doc.Seq)}
	}

	fd := h.doc.Fields[b.key.field]
	if fd == nil || len(fd.tokens)+len(fd.nums) == 0 {
		return sortValue{missing: true}
	}

	if len(fd.nums) > 0 {
		return sortValue{num: extreme(fd.nums, number.compare, b.largest())}
	}

	t := extreme(fd.tokens, func(a, b token) int { return cmp.Compare(a.term, b.term) }, b.largest())

	switch {
	case b.kind != kindBoolean:
		return sortValue{isText: true, text: t.term}
	case t.term == dynamicTrue: // a boolean sorts and reports as 0 or 1
		return sortValue{num: intNumber(1)}
	default:
		return sortValue{num: intNumber(0)}
	}
}

func (b *boundSort) largest() bool {
	return b.key.mode == modeMax || (b.key.mode == "" && b.key.desc)
}

func extreme[T any](values []T, compare func(a, b T) int, largest bool) T {
	if largest {
		return slices.MaxFunc(values, compare)
	}

	return slices.MinFunc(values, compare)
}

// compareValues orders two values of one sort key.
func (k *sortKey) compareValues(a, b sortValue) int {
	switch {
	case a.missing && b.missing:
		return 0
	case a.missing != b.missing:
		if a.missing == k.missingFirst {
			return -1
		}

		return 1
	}

	var c int

	switch {
	case a.isText:
		c = cmp.Compare(a.text, b.text)
	case k.wide:
		c = cmp.Compare(a.num.f, b.num.f)
	default:
		c = a.num.compare(b.num)
	}

	if k.desc {
		return -c
	}

	return c
}

// settle prepares the sort keys for hits of indexes that map a field in
// different ways. Whole and decimal numbers compare as floats. Text and numbers
// have no order: OpenSearch fails to merge them.
func (r *SearchRequest) settle(hits []scored) error {
	for i := range r.sort {
		holds := func(is func(v sortValue) bool) bool {
			return slices.ContainsFunc(hits, func(h scored) bool { return !h.keys[i].missing && is(h.keys[i]) })
		}

		text := holds(func(v sortValue) bool { return v.isText })
		whole := holds(func(v sortValue) bool { return !v.isText && v.num.isInt })
		decimal := holds(func(v sortValue) bool { return !v.isText && !v.num.isInt })

		if text && (whole || decimal) {
			return driver.Unsupported("a sort on [%s], which is text in one index and a number in another", r.sort[i].field)
		}

		r.sort[i].wide = whole && decimal
	}

	return nil
}

// compare orders two hits; without a sort by score, then in index order.
func (r *SearchRequest) compare(a, b *scored) int {
	if len(r.sort) == 0 {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
	}

	for i := range r.sort {
		if c := r.sort[i].compareValues(a.keys[i], b.keys[i]); c != 0 {
			return c
		}
	}

	return cmp.Or(cmp.Compare(a.x.Name, b.x.Name), cmp.Compare(a.doc.Seq, b.doc.Seq))
}

// cursor parses the search_after values. Each index reads them with its own
// mapping, or with the unmapped_type of the sort.
func (v View) cursor(sorts []boundSort, after []any) ([]sortValue, error) {
	out := make([]sortValue, len(after))

	for i, raw := range after {
		value, err := v.cursorValue(&sorts[i], raw)
		if err != nil {
			return nil, err
		}

		out[i] = value
	}

	return out, nil
}

// reached reports whether the search_after values are at or after the hit.
func (h *scored) reached(sorts []boundSort, cursor []sortValue) bool {
	for i := range cursor {
		if c := sorts[i].key.compareValues(h.keys[i], cursor[i]); c != 0 {
			return c < 0
		}
	}

	return len(cursor) > 0
}

// cursorValue parses a search_after value as the type the field sorts by.
func (v View) cursorValue(b *boundSort, raw any) (sortValue, error) {
	switch {
	case raw == nil:
		return sortValue{missing: true}, nil
	case b.kind == kindKeyword || b.kind == kindText:
		return sortValue{isText: true, text: scalarString(raw)}, nil
	case b.kind == kindDate && !isNumber(raw):
		return v.cursorDate(b, scalarString(raw))
	default:
		return cursorNumber(b, raw)
	}
}

func (v View) cursorDate(b *boundSort, s string) (sortValue, error) {
	if strings.HasPrefix(s, "now") {
		return sortValue{}, driver.NewSearchError(cerrors.Internal, "illegal_state_exception",
			"now() is not allowed in [search_after] key", driver.SearchFailure{})
	}

	ms, ok := resolveDate(s, b.formats, v.Clock.Now(), false)
	if !ok {
		return sortValue{}, badCursor(b)
	}

	return sortValue{num: intNumber(ms)}, nil
}

func badCursor(b *boundSort) error {
	return illegal("Failed to parse search_after value for field [%s].", b.key.field)
}

func isNumber(v any) bool {
	_, ok := v.(json.Number)

	return ok
}

// cursorNumber converts a number, or a string that holds one. A JSON decimal is
// cut for a field of whole numbers. A string must fit the type; only a long
// takes a decimal, rounded down.
func cursorNumber(b *boundSort, raw any) (sortValue, error) {
	s := scalarString(raw)
	num := field{kind: cursorKind(b)}

	_, _, whole := intBounds(num.kind)
	if whole && !isNumber(raw) {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return sortValue{num: intNumber(n)}, nil
		}

		f, err := strconv.ParseFloat(s, 64)
		if err != nil || num.kind != kindLong {
			return sortValue{}, badCursor(b)
		}

		s = strconv.FormatFloat(math.Floor(f), 'f', -1, 64)
	}

	n, why := num.parseNumber(s, true)
	if why != "" {
		return sortValue{}, badCursor(b)
	}

	return sortValue{num: n}, nil
}

// cursorKind is the numeric type a cursor value gets.
func cursorKind(b *boundSort) string {
	switch {
	case b.key.field == sortScore:
		return kindFloat
	case b.kind == kindDate:
		return kindLong
	case b.key.field == sortDoc, b.kind == kindBoolean:
		return kindInteger
	case b.kind == kindScaledFloat:
		return kindDouble
	default:
		return b.kind
	}
}
