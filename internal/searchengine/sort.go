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
	// wide compares numbers as doubles: the hits hold numbers of types that
	// cannot be compared exactly.
	wide bool
	// nulls is set when a hit has no text, whose sort value is null.
	nulls bool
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

// sortValue is the value of one document for one sort key. Only a text can be
// missing: a number then has the value of boundSort.missing.
type sortValue struct {
	missing bool
	isText  bool
	text    string
	num     number

	// A value of search_after can come from an index of another type. double is
	// the number as it was sent, nil for the text of a date. null is set for a
	// null that num replaces.
	double *float64
	null   bool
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
			var err error
			if f, err = x.unmapped(k.unmappedType); err != nil {
				return nil, err
			}
		}

		if err := x.sortable(f); err != nil {
			return nil, err
		}

		out = append(out, boundSort{key: k, kind: f.kind, formats: f.formats})
	}

	return out, nil
}

// unmapped is the field a sort uses for an unmapped_type.
func (x *Index) unmapped(kind string) (*field, error) {
	if kind == "string" {
		kind = kindKeyword
	}

	switch searchable, known := kindSupport(kind); {
	case !known:
		return nil, x.shardFailure(typeIllegalArgument, "No mapper found for type [%s]", kind)
	case !searchable:
		return nil, driver.Unsupported("the sort option [unmapped_type: %s]", kind)
	}

	return &field{name: "__anonymous_" + kind, kind: kind, formats: defaultDateFormat}, nil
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
		return b.missing()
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

// missing is the sort value of a document without the field. For a number it is
// the smallest or the largest value of its type, which sorts it first or last.
func (b *boundSort) missing() sortValue {
	smallest := b.key.missingFirst != b.key.desc

	switch b.kind {
	case kindText, kindKeyword:
		return sortValue{missing: true}
	case kindFloat, kindDouble, kindScaledFloat:
		if smallest {
			return sortValue{num: number{f: math.Inf(-1)}}
		}

		return sortValue{num: number{f: math.Inf(1)}}
	}

	lo, hi := int64(math.MinInt32), int64(math.MaxInt32)
	if b.kind == kindLong || b.kind == kindDate {
		lo, hi = math.MinInt64, math.MaxInt64
	}

	if smallest {
		return sortValue{num: intNumber(lo)}
	}

	return sortValue{num: intNumber(hi)}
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
		c = compareFloats(a.num.f, b.asDouble())
	default:
		c = a.num.compare(b.num)
	}

	if k.desc {
		return -c
	}

	return c
}

// asDouble is the number that v compares as with one of another type.
func (v sortValue) asDouble() float64 {
	if v.double != nil {
		return *v.double
	}

	return v.num.f
}

// settle prepares the sort keys for hits of indexes that map a field in
// different ways. Whole and decimal numbers compare as doubles, and so does a
// float with a double. Text and numbers have no order: OpenSearch fails to merge
// them.
func (r *SearchRequest) settle(hits []scored) error {
	for i := range r.sort {
		orders := map[string]bool{}

		for j := range hits {
			if hits[j].keys[i].missing {
				r.sort[i].nulls = true
			} else {
				orders[hits[j].sorts[i].order()] = true
			}
		}

		if orders[kindText] && len(orders) > 1 {
			return driver.Unsupported("a sort on [%s], which is text in one index and a number in another", r.sort[i].field)
		}

		r.sort[i].wide = len(orders) > 1
	}

	return nil
}

// order names the values that compare exactly with those of the sort.
func (b *boundSort) order() string {
	switch b.kind {
	case kindText, kindKeyword:
		return kindText
	case kindFloat:
		return kindFloat
	case kindDouble, kindScaledFloat:
		return kindDouble
	default:
		return kindLong
	}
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

// reached reports whether the search_after values are at or after the hit. It
// orders them as compare does, so that no page skips or repeats a hit.
func (r *SearchRequest) reached(h *scored) bool {
	for i := range h.cursor {
		after := h.cursor[i]
		if after.null && r.sort[i].nulls {
			after = sortValue{missing: true} // of a text, which no number equals
		}

		if c := r.sort[i].compareValues(h.keys[i], after); c != 0 {
			return c < 0
		}
	}

	return len(h.cursor) > 0
}

// cursorValue parses a search_after value as the type the field sorts by.
func (v View) cursorValue(b *boundSort, raw any) (sortValue, error) {
	switch {
	case raw == nil:
		v := b.missing()
		v.null = !v.missing

		return v, nil
	case b.kind == kindKeyword || b.kind == kindText:
		return sortValue{isText: true, text: scalarString(raw)}, nil
	case b.kind == kindDate && !isNumber(raw) && !isInfinite(raw):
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

// isInfinite reports whether v is the infinity that stands for a missing decimal.
func isInfinite(v any) bool { return v == infinity || v == "-"+infinity }

// cursorNumber converts a number, or a string that holds one. A number that is
// too large becomes the nearest one that the field can have or compare with: it
// can come from an index with a wider type.
func cursorNumber(b *boundSort, raw any) (sortValue, error) {
	s := scalarString(raw)

	f, ok := parseDecimal(s)
	if isInfinite(raw) {
		f, ok = math.Inf(1), true
		if s != infinity {
			f = math.Inf(-1)
		}
	}

	if !ok {
		return sortValue{}, badCursor(b)
	}

	n := number{f: f}

	kind := cursorKind(b)
	if _, _, whole := intBounds(kind); whole {
		if n, ok = wholeCursor(raw, f, kind); !ok {
			return sortValue{}, badCursor(b)
		}
	} else if kind == kindFloat {
		n.f = float64(float32(f))
	}

	return sortValue{num: n, double: &f}, nil
}

// wholeCursor converts raw, whose value is about f, for a field of whole numbers.
// A JSON decimal is cut. A string must fit the type; only a long takes a decimal
// in one, rounded down.
func wholeCursor(raw any, f float64, kind string) (number, bool) {
	s := scalarString(raw)

	if !isNumber(raw) && !math.IsInf(f, 0) {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			lo, hi, _ := intBounds(kind)

			return intNumber(n), n >= lo && n <= hi
		}

		if kind != kindLong {
			return number{}, false
		}

		f = math.Floor(f)
		s = strconv.FormatFloat(f, 'f', -1, 64)
	}

	n, _, ok := wholePart(s, f)

	switch {
	case ok:
		return intNumber(n), true
	case f > 0:
		return intNumber(math.MaxInt64), true
	default:
		return intNumber(math.MinInt64), true
	}
}

// cursorKind is the numeric type a cursor value gets.
func cursorKind(b *boundSort) string {
	switch {
	case b.key.field == sortScore:
		return kindFloat
	case b.kind == kindDate:
		return kindLong
	case b.key.field == sortDoc, slices.Contains([]string{kindBoolean, kindShort, kindByte}, b.kind):
		return kindInteger
	case b.kind == kindScaledFloat:
		return kindDouble
	default:
		return b.kind
	}
}
