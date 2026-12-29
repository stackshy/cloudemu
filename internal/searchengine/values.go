package searchengine

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// arrayPositionGap separates the values of a text array, so a phrase does not
// match across two values.
const arrayPositionGap = 100

// number is a numeric or date value. Integers stay exact.
type number struct {
	i     int64
	f     float64
	isInt bool
}

func intNumber(i int64) number { return number{i: i, f: float64(i), isInt: true} }

func (n number) compare(o number) int {
	if n.isInt && o.isInt {
		return cmp.Compare(n.i, o.i)
	}

	return cmp.Compare(n.f, o.f)
}

func (n number) json() any {
	if n.isInt {
		return n.i
	}

	return n.f
}

// fieldData is what one document holds in one field.
type fieldData struct {
	// tokens are the indexed terms: analyzed for text, whole values otherwise.
	tokens []token
	nums   []number
}

// extraction walks a document: first to find the fields dynamic mapping must
// add, then to index the values.
type extraction struct {
	x       *Index
	schema  *Schema
	added   map[string]any
	values  map[string][]any
	docID   string
	dateOff bool
	// restoring re-indexes a stored document: nothing in it can be rejected or
	// added to the mapping any more.
	restoring bool
}

// IndexSource maps a parsed document: it returns the indexed fields, and the
// new mapping and schema when dynamic mapping added a field.
func (x *Index) IndexSource(id string, src map[string]any) (
	data Fields, mapping map[string]any, sch *Schema, err error,
) {
	e := &extraction{
		x: x, schema: x.Schema, added: map[string]any{}, values: map[string][]any{}, docID: id,
		dateOff: scalarString(x.Mapping["date_detection"]) == dynamicFalse,
	}

	if oerr := e.object(src, "", *x.Schema.objects[""], 1); oerr != nil {
		return nil, nil, nil, oerr
	}

	if len(e.added) > 0 {
		if mapping, err = MergeMapping(x.Mapping, map[string]any{keyProperties: e.added}); err != nil {
			return nil, nil, nil, err
		}

		if sch, err = x.CompileMapping(mapping); err != nil {
			return nil, nil, nil, err
		}

		e.schema = sch
	}

	data, err = e.index()

	return data, mapping, sch, err
}

// Reindex rebuilds the indexed fields of a document that is already stored.
func (x *Index) Reindex(id string, src map[string]any) (Fields, error) {
	e := &extraction{x: x, schema: x.Schema, values: map[string][]any{}, docID: id, restoring: true}

	if err := e.object(src, "", *x.Schema.objects[""], 1); err != nil {
		return nil, err
	}

	return e.index()
}

// index builds the data of every field that has a value.
func (e *extraction) index() (Fields, error) {
	data := Fields{}

	for _, path := range slices.Sorted(maps.Keys(e.values)) {
		for _, f := range e.schema.bySource[path] {
			fd, err := f.index(e.values[path], e.docID)
			if err != nil && !e.restoring {
				return nil, err
			}

			if fd != nil {
				data[f.name] = fd
			}
		}
	}

	return data, nil
}

func (e *extraction) object(src map[string]any, prefix string, parent object, depth int) error {
	if depth > maxObjectDepth {
		return illegal("Limit of mapping depth [%d] has been exceeded due to object field [%s]", maxObjectDepth, prefix)
	}

	for _, k := range slices.Sorted(maps.Keys(src)) {
		if strings.Trim(k, ".") == "" || strings.HasPrefix(k, ".") || strings.HasSuffix(k, ".") {
			return mapperParsing("failed to parse: field name [%s] is not valid", k)
		}

		if err := e.value(src[k], prefix+k, parent, depth); err != nil {
			return err
		}
	}

	return nil
}

// value handles one member of an object, flattening arrays.
func (e *extraction) value(v any, path string, parent object, depth int) error {
	switch t := v.(type) {
	case []any:
		for _, el := range t {
			if err := e.value(el, path, parent, depth); err != nil {
				return err
			}
		}

		return nil
	case map[string]any:
		return e.member(t, path, parent, depth)
	default:
		return e.scalar(v, path, parent)
	}
}

func (e *extraction) member(v map[string]any, path string, parent object, depth int) error {
	if obj, ok := e.schema.objects[path]; ok {
		if obj.disabled {
			return nil
		}

		return e.object(v, path+".", *obj, depth+1)
	}

	if f, ok := e.schema.fields[path]; ok {
		if kindSearchable(f.kind) && !e.restoring {
			return f.parseError(e.docID, compactJSON(v), "Can't get text on a START_OBJECT")
		}

		return nil // an object-valued type, such as geo_point, stored only
	}

	parent = e.nearest(path, parent)

	if add, err := e.mayAdd(path, &parent); !add {
		return err
	}

	if len(v) == 0 {
		e.addDynamic(path, map[string]any{keyType: kindObject})
	}

	return e.object(v, path+".", parent, depth+1)
}

func kindSearchable(kind string) bool {
	ok, _ := kindSupport(kind)

	return ok
}

// nearest returns the settings of the closest mapped object around path, which
// a dotted name can reach past parent.
func (e *extraction) nearest(path string, parent object) object {
	for i := strings.LastIndexByte(path, '.'); i > 0; i = strings.LastIndexByte(path[:i], '.') {
		if obj, ok := e.schema.objects[path[:i]]; ok {
			return *obj
		}
	}

	return parent
}

// mayAdd reports whether dynamic mapping adds an unmapped field below parent. A
// strict mapping rejects the document instead.
func (e *extraction) mayAdd(path string, parent *object) (bool, error) {
	switch {
	case parent.disabled || parent.dynamic == dynamicFalse || e.restoring:
		return false, nil
	case parent.dynamic == dynamicStrict:
		return false, strictError(path)
	default:
		return true, nil
	}
}

func strictError(path string) error {
	return badRequest(typeStrictMapping, "mapping set to strict, dynamic introduction of [%s] within [_doc] is not allowed", path)
}

func (e *extraction) scalar(v any, path string, parent object) error {
	if _, ok := e.schema.bySource[path]; ok {
		e.values[path] = append(e.values[path], v)

		return nil
	}

	if obj, ok := e.schema.objects[path]; ok {
		if v == nil || obj.disabled || e.restoring {
			return nil
		}

		return mapperParsing("object mapping for [%s] tried to parse field [%s] as object, but found a concrete value", path, path)
	}

	if v == nil {
		return nil
	}

	parent = e.nearest(path, parent)

	if add, err := e.mayAdd(path, &parent); !add {
		return err
	}

	if _, seen := e.values[path]; !seen {
		e.addDynamic(path, e.infer(v))
	}

	e.values[path] = append(e.values[path], v)

	return nil
}

// addDynamic records a new field under its nested "properties" path.
func (e *extraction) addDynamic(path string, def map[string]any) {
	props := e.added

	parts := strings.Split(path, ".")
	for i, p := range parts[:len(parts)-1] {
		next, ok := props[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			props[p] = next
		}

		sub, ok := next[keyProperties].(map[string]any)
		if !ok {
			sub = map[string]any{}
			next[keyProperties] = sub
		}

		// An existing nested object keeps its type when the addition is merged.
		if o := e.schema.objects[strings.Join(parts[:i+1], ".")]; o != nil && o.nested {
			next[keyType] = kindNested
		}

		props = sub
	}

	if _, exists := props[parts[len(parts)-1]]; !exists {
		props[parts[len(parts)-1]] = def
	}
}

// infer picks the type dynamic mapping gives a JSON value.
func (e *extraction) infer(v any) map[string]any {
	switch t := v.(type) {
	case bool:
		return map[string]any{keyType: kindBoolean}
	case json.Number:
		if strings.ContainsAny(t.String(), ".eE") {
			return map[string]any{keyType: kindFloat}
		}

		return map[string]any{keyType: kindLong}
	default:
		s := scalarString(v)
		if !e.dateOff && strings.ContainsAny(s, ":-/") {
			if _, ok := parseISO(s); ok {
				return map[string]any{keyType: kindDate}
			}

			if _, ok := parseDate(s, "yyyy/MM/dd HH:mm:ss||yyyy/MM/dd"); ok {
				return map[string]any{keyType: kindDate, keyFormat: slashDateFormat}
			}
		}

		return map[string]any{keyType: kindText, keyFields: map[string]any{
			kindKeyword: map[string]any{keyType: kindKeyword, paramIgnoreAbove: json.Number(strconv.Itoa(dynamicIgnoreAbove))},
		}}
	}
}

func (f *field) parseError(id, preview, cause string) *cerrors.Error {
	return rejected(typeMapperParsing, driver.SearchFailure{Cause: &driver.SearchFailureCause{Type: typeIllegalArgument, Reason: cause}},
		"failed to parse field [%s] of type [%s] in document with id '%s'. Preview of field's value: '%s'",
		f.name, f.kind, id, preview)
}

// index turns the values of one document into searchable data. It returns nil
// when nothing is indexed.
func (f *field) index(values []any, id string) (*fieldData, error) {
	if f.unsupported != "" && !kindSearchable(f.kind) {
		return nil, nil //nolint:nilnil // a stored-only field has no data and no error
	}

	fd := &fieldData{}
	pos := 0

	for _, v := range values {
		if v == nil {
			if v = f.nullValue; v == nil {
				continue
			}
		}

		if err := f.indexValue(fd, v, &pos); err != "" {
			if f.ignoreMalformed {
				continue
			}

			return nil, f.parseError(id, scalarString(v), err)
		}
	}

	if len(fd.tokens) == 0 && len(fd.nums) == 0 {
		return nil, nil //nolint:nilnil // no value to index is not an error
	}

	return fd, nil
}

// indexValue adds one value to fd; it returns why the value does not fit.
func (f *field) indexValue(fd *fieldData, v any, pos *int) string {
	switch f.kind {
	case kindText:
		terms := analyze(f.analyzer, scalarString(v))
		for i, t := range terms {
			fd.tokens = append(fd.tokens, token{term: t, pos: *pos + i})
		}

		*pos += len(terms) + arrayPositionGap
	case kindKeyword:
		s := scalarString(v)
		if f.ignoreAbove > 0 && utf8.RuneCountInString(s) > f.ignoreAbove {
			return ""
		}

		fd.tokens = append(fd.tokens, token{term: s})
	case kindBoolean:
		s, ok := boolTerm(v)
		if !ok {
			return fmt.Sprintf("Failed to parse value [%s] as only [true] or [false] are allowed.", scalarString(v))
		}

		fd.tokens = append(fd.tokens, token{term: s})
	case kindDate:
		return f.indexDate(fd, v)
	default:
		return f.indexNumber(fd, v)
	}

	return ""
}

func (f *field) indexNumber(fd *fieldData, v any) string {
	if _, isString := v.(string); isString && f.noCoerce {
		return "Integer value passed as String"
	}

	n, why := f.parseNumber(scalarString(v), true)
	if why == "" {
		fd.nums = append(fd.nums, n)
	}

	return why
}

func (f *field) indexDate(fd *fieldData, v any) string {
	if f.unsupported != "" {
		return "" // a format the engine cannot parse: stored, never searched
	}

	p, ok := parseDate(scalarString(v), f.formats)
	if !ok {
		return fmt.Sprintf("failed to parse date field [%s] with format [%s]", scalarString(v), f.formats)
	}

	fd.nums = append(fd.nums, intNumber(p.start.UnixMilli()))

	return ""
}

func boolTerm(v any) (string, bool) {
	switch s := scalarString(v); s {
	case "true", dynamicFalse:
		return s, true
	case "":
		return dynamicFalse, true
	default:
		return "", false
	}
}

// intBounds returns the range of an integer type.
func intBounds(kind string) (lo, hi int64, isInt bool) {
	switch kind {
	case kindLong:
		return math.MinInt64, math.MaxInt64, true
	case kindInteger:
		return math.MinInt32, math.MaxInt32, true
	case kindShort:
		return math.MinInt16, math.MaxInt16, true
	case kindByte:
		return math.MinInt8, math.MaxInt8, true
	default:
		return 0, 0, false
	}
}

// parseNumber parses s for a numeric field. With truncate set a decimal is cut
// to an integer field's value, as indexing does; a query keeps it.
func (f *field) parseNumber(s string, truncate bool) (n number, why string) {
	lo, hi, isInt := intBounds(f.kind)

	if i, err := strconv.ParseInt(s, 10, 64); err == nil && isInt {
		if truncate && (i < lo || i > hi) {
			return number{}, fmt.Sprintf("Value [%s] is out of range for a %s", s, f.kind)
		}

		return intNumber(i), ""
	}

	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || strings.ContainsAny(s, "xX_") {
		return number{}, "For input string: " + strconv.Quote(s)
	}

	return f.convert(v, s, truncate, isInt)
}

func (f *field) convert(v float64, s string, truncate, isInt bool) (n number, why string) {
	lo, hi, _ := intBounds(f.kind)

	switch {
	case isInt && truncate:
		v = math.Trunc(v)
		// float64(MaxInt64) rounds up to 2^63, which int64 cannot hold.
		if v < float64(lo) || v > float64(hi) || v >= math.MaxInt64 {
			return number{}, fmt.Sprintf("Value [%s] is out of range for a %s", s, f.kind)
		}

		return intNumber(int64(v)), ""
	case f.kind == kindFloat:
		v = float64(float32(v))
	case f.kind == kindScaledFloat && truncate:
		v = math.Round(v*f.scalingFactor) / f.scalingFactor
	}

	return number{f: v}, ""
}
