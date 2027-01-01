package searchengine

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// arrayPositionGap separates the values of a text array, so a phrase does not
// match across two values.
const arrayPositionGap = 100

// maxTermBytes is the longest term an index holds.
const maxTermBytes = 32766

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

	return compareFloats(n.f, o.f)
}

// compareFloats orders -0.0 before 0.0, as the index does.
func compareFloats(a, b float64) int {
	if a == 0 && b == 0 {
		return cmp.Compare(math.Copysign(1, a), math.Copysign(1, b))
	}

	return cmp.Compare(a, b)
}

// infinity is how JSON carries an infinite sort value.
const infinity = "Infinity"

func (n number) json() any {
	switch {
	case n.isInt:
		return n.i
	case math.IsInf(n.f, 1):
		return infinity
	case math.IsInf(n.f, -1):
		return "-" + infinity
	case n.f == 0 && math.Signbit(n.f):
		return json.Number("-0.0") // "-0" is a whole number, which has no sign
	default:
		return n.f
	}
}

// exact writes n so that it reads back as the same number.
func (n number) exact() json.Number {
	if n.isInt {
		return json.Number(strconv.FormatInt(n.i, 10))
	}

	return json.Number(strconv.FormatFloat(n.f, 'g', -1, 64))
}

// fieldData is what one document holds in one field. A text field with a value
// that has no terms, such as "", is there without tokens: it exists, but no
// query finds a term in it and it counts in no statistics.
type fieldData struct {
	// tokens are the indexed terms: analyzed for text, whole values otherwise.
	tokens []token
	nums   []number
}

// extraction walks a document: first to find the fields dynamic mapping must
// add, then to index the values.
type extraction struct {
	x      *Index
	schema *Schema
	added  map[string]any
	// pending are the dynamic fields of added by path. An object among them, or
	// around one, has a nil definition.
	pending map[string]map[string]any
	values  map[string][]any
	docID   string
	dateOff bool
	// depthLimit is how deep the objects of the document may be nested.
	depthLimit int
	// restoring re-indexes a stored document: nothing in it can be rejected or
	// added to the mapping any more.
	restoring bool
}

// IndexSource maps a parsed document: it returns the indexed fields, and the
// new mapping and schema when dynamic mapping added a field.
func (x *Index) IndexSource(id string, src map[string]any) (
	data Fields, mapping map[string]any, sch *Schema, err error,
) {
	limit, err := x.depthLimit()
	if err != nil {
		return nil, nil, nil, err
	}

	e := &extraction{
		x: x, schema: x.Schema, added: map[string]any{}, pending: map[string]map[string]any{}, values: map[string][]any{}, docID: id,
		dateOff: scalarString(x.Mapping["date_detection"]) == dynamicFalse, depthLimit: limit,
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
	if depth > e.depthLimit && !e.restoring {
		return illegal("Limit of mapping depth [%d] has been exceeded due to object field [%s]", e.depthLimit, strings.TrimSuffix(prefix, "."))
	}

	for _, k := range slices.Sorted(maps.Keys(src)) {
		if strings.Trim(k, ".") == "" || strings.HasPrefix(k, ".") || strings.HasSuffix(k, ".") {
			if e.restoring {
				continue // stored where the mapping did not look at the name
			}

			return mapperParsing("failed to parse: field name [%s] is not valid", k)
		}

		// A dotted name can reach into an object that is not indexed.
		if e.nearest(prefix+k, parent).disabled {
			continue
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

	if err := e.claim(path, nil); err != nil {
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

	def := e.infer(v)
	if err := e.claim(path, def); err != nil {
		return err
	}

	e.addDynamic(path, def)
	e.values[path] = append(e.values[path], v)

	return nil
}

// claim records the definition dynamic mapping gives path, nil for an object.
// Values of one document that need different ones conflict.
func (e *extraction) claim(path string, def map[string]any) error {
	for i := strings.IndexByte(path, '.'); i > 0; i = nextDot(path, i) {
		if err := e.claimOne(path[:i], nil); err != nil {
			return err
		}
	}

	return e.claimOne(path, def)
}

// nextDot returns the index of the first dot of path after i, or -1.
func nextDot(path string, i int) int {
	n := strings.IndexByte(path[i+1:], '.')
	if n < 0 {
		return -1
	}

	return i + 1 + n
}

func (e *extraction) claimOne(path string, def map[string]any) error {
	old, seen := e.pending[path]

	switch {
	case !seen:
		e.pending[path] = def

		return nil
	case old == nil && def == nil:
		return nil
	default:
		return mergeProperty(CloneMap(old), def, path)
	}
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
			v = f.nullValue
		}

		if v == nil {
			continue
		}

		if why := f.indexValue(fd, v, &pos); why != "" && !f.ignoreMalformed {
			return nil, f.parseError(id, scalarString(v), why)
		}
	}

	if err := f.checkTerms(fd); err != nil {
		return nil, err
	}

	if !f.exists(fd, pos) {
		return nil, nil //nolint:nilnil // no value to index is not an error
	}

	return fd, nil
}

// exists reports whether the index knows that the document has the field. pos is
// the position after its last text value, zero without one.
func (f *field) exists(fd *fieldData, pos int) bool {
	switch f.kind {
	case kindText:
		return pos > 0 && (!f.notIndexed || (f.stored && f.noNorms))
	case kindBoolean:
		return len(fd.tokens) > 0
	default:
		return len(fd.tokens)+len(fd.nums) > 0 && (!f.notIndexed || !f.noDocValues || f.stored)
	}
}

// checkTerms rejects a term that is too long for the index.
func (f *field) checkTerms(fd *fieldData) error {
	if f.notIndexed && (f.kind == kindText || f.noDocValues) {
		return nil
	}

	if slices.ContainsFunc(fd.tokens, func(t token) bool { return len(t.term) > maxTermBytes }) {
		return illegal("Document contains at least one immense term in field=%q (whose UTF8 encoding is longer than the max length %d), "+
			"all of which were skipped.  Please correct the analyzer to not produce such immense terms.", f.name, maxTermBytes)
	}

	return nil
}

// utf16Len is the length of s as Java counts it.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += max(utf16.RuneLen(r), 1)
	}

	return n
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
		if utf16Len(s) > f.ignoreAbove {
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
	s := scalarString(v)

	if _, isString := v.(string); isString && f.noCoerce {
		return f.javaType() + " value passed as String"
	}

	if f.noCoerce && f.hasFraction(s) {
		return s + " cannot be converted to " + f.javaType() + " without data loss"
	}

	n, why := f.parseNumber(numberText(v), true)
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

// javaType names the type a JSON number is read as for the field.
func (f *field) javaType() string {
	switch f.kind {
	case kindLong:
		return "Long"
	case kindInteger, kindByte:
		return "Integer"
	case kindShort:
		return "Short"
	case kindFloat:
		return "Float"
	default:
		return "Double"
	}
}

// hasFraction reports whether s is a decimal that an integer field would cut.
func (f *field) hasFraction(s string) bool {
	_, _, isInt := intBounds(f.kind)
	v, err := strconv.ParseFloat(s, 64)

	if !isInt || err != nil {
		return false
	}

	_, fraction, _ := wholePart(s, v)

	return fraction
}

// wholePart cuts the decimal s, whose value is about v, to an integer without
// rounding it to a float first. ok is false when an int64 cannot hold it.
func wholePart(s string, v float64) (whole int64, fraction, ok bool) {
	switch {
	case math.Abs(v) < 1:
		return 0, v != 0, true
	case math.Abs(v) > math.MaxInt64:
		return 0, false, false
	}

	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, false, false
	}

	n := new(big.Int).Quo(r.Num(), r.Denom())

	return n.Int64(), !r.IsInt(), n.IsInt64()
}

// numberText is the text of a number. Only a string or a decimal holds a
// negative zero.
func numberText(v any) string {
	if v == json.Number("-0") {
		return "0"
	}

	return scalarString(v)
}

// parseNumber parses s for a numeric field. With truncate set a decimal is cut
// to an integer field's value, as indexing does; a query keeps it.
func (f *field) parseNumber(s string, truncate bool) (n number, why string) {
	v, ok := parseDecimal(s)
	if !ok {
		return number{}, "For input string: " + strconv.Quote(s)
	}

	if _, _, isInt := intBounds(f.kind); isInt {
		return f.cut(v, s, truncate)
	}

	switch f.kind {
	case kindFloat:
		v = float64(float32(v))
		if math.IsInf(v, 0) {
			return number{}, "[float] supports only finite values, but got [" + s + "]"
		}
	case kindScaledFloat:
		if truncate || v == 0 {
			v = f.scaled(v)
		}
	}

	return number{f: v}, ""
}

// parseDecimal parses a finite number that is written as a decimal.
func parseDecimal(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)

	return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && !strings.ContainsAny(s, "xX_")
}

// cut turns the decimal s, whose value is about v, into the value of an integer
// field.
func (f *field) cut(v float64, s string, truncate bool) (n number, why string) {
	lo, hi, _ := intBounds(f.kind)

	whole, fraction, ok := wholePart(s, v)
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		whole, fraction, ok = i, false, true
	}

	switch {
	case truncate && (!ok || whole < lo || whole > hi):
		return number{}, fmt.Sprintf("Value [%s] is out of range for a %s", s, f.kind)
	case truncate || (ok && !fraction):
		return intNumber(whole), ""
	default:
		return number{f: v}, ""
	}
}

// scaled is the value a scaled_float field keeps of v: a long that counts
// units of 1/scaling_factor. Java rounds a half up, also a negative one, and
// ends at the bounds of a long.
func (f *field) scaled(v float64) float64 {
	const half = 0.5

	v *= f.scalingFactor

	whole := math.Floor(v)
	if v-whole >= half {
		whole++
	}

	if whole == 0 {
		return 0 // not the negative one
	}

	return min(max(whole, math.MinInt64), math.MaxInt64) / f.scalingFactor
}
