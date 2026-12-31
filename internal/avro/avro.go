// Package avro checks messages against Avro schemas. It models just enough of
// a schema to decide whether a message conforms
// (https://avro.apache.org/docs/1.11.1/specification/).
package avro

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
)

const (
	kindNull    = "null"
	kindBoolean = "boolean"
	kindBytes   = "bytes"
	kindInt     = "int"
	kindLong    = "long"
	kindFloat   = "float"
	kindDouble  = "double"
	kindString  = "string"
	kindRecord  = "record"
	kindEnum    = "enum"
	kindArray   = "array"
	kindMap     = "map"
	kindFixed   = "fixed"
	kindUnion   = "union"

	maxDepth = 64

	// Binary decoding visits are budgeted from the message length, because
	// nested records of zero-width types grow exponentially without consuming
	// input. Well-formed data needs a few visits per byte.
	minWork     = 1 << 14
	workPerByte = 16
	maxWork     = 1 << 26

	// maxFixedSize is the largest fixed type; nothing bigger fits a message.
	maxFixedSize = 10 << 20

	floatBytes  = 4
	doubleBytes = 8
)

var errSchema = errors.New("invalid Avro schema")

// Schema is a parsed Avro schema.
type Schema struct {
	kind    string
	name    string
	fields  []field
	symbols []string
	items   *Schema // array items or map values
	size    int
	union   []*Schema
	// zeroWidth marks types whose binary encoding is empty.
	zeroWidth bool
}

type field struct {
	name string
	typ  *Schema
}

type parser struct {
	named     map[string]*Schema
	namespace string // of the enclosing named type
}

// Parse reads a schema definition in JSON.
func Parse(def string) (*Schema, error) {
	var v any
	if err := json.Unmarshal([]byte(def), &v); err != nil {
		return nil, err
	}

	p := &parser{named: map[string]*Schema{}}

	return p.parse(v, 0)
}

func (p *parser) parse(v any, depth int) (*Schema, error) {
	if depth > maxDepth {
		return nil, errSchema
	}

	switch t := v.(type) {
	case string:
		return p.ref(t)
	case []any:
		return p.parseUnion(t, depth)
	case map[string]any:
		return p.parseObject(t, depth)
	}

	return nil, errSchema
}

func isPrimitive(name string) bool {
	switch name {
	case kindNull, kindBoolean, kindInt, kindLong, kindFloat, kindDouble, kindBytes, kindString:
		return true
	}

	return false
}

func (p *parser) ref(name string) (*Schema, error) {
	if isPrimitive(name) {
		return &Schema{kind: name, zeroWidth: name == kindNull}, nil
	}

	if t, ok := p.named[fullName(p.namespace, name)]; ok {
		return t, nil
	}

	if t, ok := p.named[name]; ok {
		return t, nil
	}

	return nil, errSchema
}

// fullName qualifies an undotted name with a namespace.
func fullName(namespace, name string) string {
	if namespace == "" || strings.Contains(name, ".") {
		return name
	}

	return namespace + "." + name
}

func (p *parser) parseUnion(branches []any, depth int) (*Schema, error) {
	u := &Schema{kind: kindUnion}

	for _, b := range branches {
		t, err := p.parse(b, depth+1)
		if err != nil || t.kind == kindUnion {
			return nil, errSchema
		}

		u.union = append(u.union, t)
	}

	if len(u.union) == 0 {
		return nil, errSchema
	}

	return u, nil
}

func (p *parser) parseObject(o map[string]any, depth int) (*Schema, error) {
	kind, ok := o["type"].(string)
	if !ok {
		return p.parse(o["type"], depth+1)
	}

	switch kind {
	case kindArray:
		return p.parseContainer(kind, o["items"], depth)
	case kindMap:
		return p.parseContainer(kind, o["values"], depth)
	case kindRecord, kindEnum, kindFixed:
		return p.parseNamed(kind, o, depth)
	}

	return p.ref(kind)
}

func (p *parser) parseContainer(kind string, of any, depth int) (*Schema, error) {
	items, err := p.parse(of, depth+1)
	if err != nil {
		return nil, err
	}

	return &Schema{kind: kind, items: items}, nil
}

func (p *parser) parseNamed(kind string, o map[string]any, depth int) (*Schema, error) {
	name, _ := o["name"].(string)
	if name == "" {
		return nil, errSchema
	}

	namespace, ok := o["namespace"].(string)
	if !ok {
		namespace = p.namespace
	}

	t := &Schema{kind: kind, name: fullName(namespace, name)}
	p.named[t.name] = t

	outer := p.namespace
	p.namespace = t.name[:max(strings.LastIndex(t.name, "."), 0)]

	defer func() { p.namespace = outer }()

	switch kind {
	case kindEnum:
		err := t.parseSymbols(o["symbols"])

		return t, err
	case kindFixed:
		size, ok := o["size"].(float64)
		if !ok || size < 0 || size > maxFixedSize {
			return nil, errSchema
		}

		t.size = int(size)
		t.zeroWidth = t.size == 0

		return t, nil
	}

	if err := p.parseFields(t, o["fields"], depth); err != nil {
		return nil, err
	}

	// Set after the fields, so a self reference counts as taking bytes.
	t.zeroWidth = !slices.ContainsFunc(t.fields, func(f field) bool { return !f.typ.zeroWidth })

	return t, nil
}

func (t *Schema) parseSymbols(v any) error {
	list, _ := v.([]any)
	for _, s := range list {
		sym, ok := s.(string)
		if !ok {
			return errSchema
		}

		t.symbols = append(t.symbols, sym)
	}

	if len(t.symbols) == 0 {
		return errSchema
	}

	return nil
}

func (p *parser) parseFields(t *Schema, v any, depth int) error {
	list, ok := v.([]any)
	if !ok {
		return errSchema
	}

	for _, f := range list {
		o, _ := f.(map[string]any)

		name, _ := o["name"].(string)
		if name == "" {
			return errSchema
		}

		ft, err := p.parse(o["type"], depth+1)
		if err != nil {
			return err
		}

		t.fields = append(t.fields, field{name: name, typ: ft})
	}

	return nil
}

// MatchJSON reports whether data is the Avro JSON encoding of t.
func (t *Schema) MatchJSON(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return false
	}

	return t.jsonValue(v, 0)
}

func (t *Schema) jsonValue(v any, depth int) bool {
	if depth > maxDepth {
		return false
	}

	switch t.kind {
	case kindRecord:
		return t.jsonRecord(v, depth)
	case kindArray, kindMap:
		return t.jsonContainer(v, depth)
	case kindUnion:
		return t.jsonUnion(v, depth)
	}

	return t.jsonScalar(v)
}

func (t *Schema) jsonScalar(v any) bool {
	switch x := v.(type) {
	case nil:
		return t.kind == kindNull
	case bool:
		return t.kind == kindBoolean
	case json.Number:
		return t.jsonNumber(x)
	case string:
		return t.jsonString(x)
	}

	return false
}

func (t *Schema) jsonNumber(n json.Number) bool {
	switch t.kind {
	case kindFloat, kindDouble:
		return true
	case kindInt:
		i, err := n.Int64()
		return err == nil && i >= math.MinInt32 && i <= math.MaxInt32
	case kindLong:
		_, err := n.Int64()
		return err == nil
	}

	return false
}

func (t *Schema) jsonString(s string) bool {
	switch t.kind {
	case kindString, kindBytes:
		return true
	case kindFixed:
		return len([]rune(s)) == t.size
	case kindEnum:
		return t.hasSymbol(s)
	}

	return false
}

func (t *Schema) hasSymbol(s string) bool {
	for _, sym := range t.symbols {
		if sym == s {
			return true
		}
	}

	return false
}

func (t *Schema) jsonRecord(v any, depth int) bool {
	o, ok := v.(map[string]any)
	if !ok || len(o) != len(t.fields) {
		return false
	}

	for _, f := range t.fields {
		fv, has := o[f.name]
		if !has || !f.typ.jsonValue(fv, depth+1) {
			return false
		}
	}

	return true
}

func (t *Schema) jsonContainer(v any, depth int) bool {
	var values []any

	switch x := v.(type) {
	case []any:
		if t.kind != kindArray {
			return false
		}

		values = x
	case map[string]any:
		if t.kind != kindMap {
			return false
		}

		for _, e := range x {
			values = append(values, e)
		}
	default:
		return false
	}

	for _, e := range values {
		if !t.items.jsonValue(e, depth+1) {
			return false
		}
	}

	return true
}

// jsonUnion accepts null for a null branch, and otherwise the single-key object
// {"<branch type>": value}.
func (t *Schema) jsonUnion(v any, depth int) bool {
	o, ok := v.(map[string]any)

	for _, b := range t.union {
		if v == nil && b.kind == kindNull {
			return true
		}

		name := b.kind
		if b.name != "" {
			name = b.name
		}

		if inner, has := o[name]; ok && len(o) == 1 && has {
			return b.jsonValue(inner, depth+1)
		}
	}

	return false
}

// MatchBinary reports whether data is exactly the Avro binary encoding of t.
func (t *Schema) MatchBinary(data []byte) bool {
	r := &reader{data: data, work: min(minWork+workPerByte*len(data), maxWork)}

	return t.binaryValue(r, 0) && len(r.data) == 0
}

type reader struct {
	data []byte
	work int // values it may still decode
}

func (r *reader) long() (int64, bool) {
	v, n := binary.Varint(r.data)
	if n <= 0 {
		return 0, false
	}

	r.data = r.data[n:]

	return v, true
}

func (r *reader) skip(n int64) bool {
	if n < 0 || n > int64(len(r.data)) {
		return false
	}

	r.data = r.data[n:]

	return true
}

func (t *Schema) binaryValue(r *reader, depth int) bool {
	r.work--
	if depth > maxDepth || r.work < 0 {
		return false
	}

	switch t.kind {
	case kindRecord:
		return t.binaryRecord(r, depth)
	case kindArray, kindMap:
		return t.binaryBlocks(r, depth)
	case kindUnion:
		i, ok := r.long()

		return ok && i >= 0 && i < int64(len(t.union)) && t.union[i].binaryValue(r, depth+1)
	}

	return t.binaryScalar(r)
}

func (t *Schema) binaryRecord(r *reader, depth int) bool {
	for _, f := range t.fields {
		if !f.typ.binaryValue(r, depth+1) {
			return false
		}
	}

	return true
}

func (t *Schema) binaryScalar(r *reader) bool {
	switch t.kind {
	case kindNull:
		return true
	case kindBoolean:
		return len(r.data) > 0 && r.data[0] <= 1 && r.skip(1)
	case kindFloat:
		return r.skip(floatBytes)
	case kindDouble:
		return r.skip(doubleBytes)
	case kindFixed:
		return r.skip(int64(t.size))
	}

	return t.binaryVarint(r)
}

// binaryVarint reads the types that start with a zig-zag varint.
func (t *Schema) binaryVarint(r *reader) bool {
	v, ok := r.long()
	if !ok {
		return false
	}

	switch t.kind {
	case kindInt:
		return v >= math.MinInt32 && v <= math.MaxInt32
	case kindEnum:
		return v >= 0 && v < int64(len(t.symbols))
	case kindBytes, kindString:
		return r.skip(v)
	}

	return true
}

// binaryBlocks reads array or map blocks up to the zero terminator.
func (t *Schema) binaryBlocks(r *reader, depth int) bool {
	for {
		n, ok := r.long()
		if !ok || n == 0 {
			return ok
		}

		// A negative count is followed by the block's byte size.
		if n < 0 {
			if _, ok := r.long(); !ok {
				return false
			}

			n = -n
		}

		if !t.countFits(r, n) || !t.binaryItems(r, n, depth) {
			return false
		}
	}
}

// countFits bounds a block count. Each item takes at least one byte, except
// array items of a zero-width type, which only the work budget bounds.
func (t *Schema) countFits(r *reader, n int64) bool {
	limit := len(r.data)
	if t.kind == kindArray && t.items.zeroWidth {
		limit = r.work
	}

	return n > 0 && n <= int64(limit)
}

func (t *Schema) binaryItems(r *reader, n int64, depth int) bool {
	key := Schema{kind: kindString}

	for range n {
		if t.kind == kindMap && !key.binaryScalar(r) {
			return false
		}

		if !t.items.binaryValue(r, depth+1) {
			return false
		}
	}

	return true
}
