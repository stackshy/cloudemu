package pubsubschema

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
)

// A minimal Avro schema model, enough to decide whether a published message
// conforms (https://avro.apache.org/docs/1.11.1/specification/).

const (
	avroNull    = "null"
	avroBoolean = "boolean"
	avroBytes   = "bytes"
	avroInt     = "int"
	avroLong    = "long"
	avroFloat   = "float"
	avroDouble  = "double"
	avroString  = "string"
	avroRecord  = "record"
	avroEnum    = "enum"
	avroArray   = "array"
	avroMap     = "map"
	avroFixed   = "fixed"
	avroUnion   = "union"

	maxAvroDepth = 64

	// Binary decoding visits are budgeted from the message length, because
	// nested records of zero-width types grow exponentially without consuming
	// input. Well-formed data needs a few visits per byte.
	minAvroWork     = 1 << 14
	avroWorkPerByte = 16
	maxAvroWork     = 1 << 26

	floatBytes  = 4
	doubleBytes = 8
)

var errAvroSchema = errors.New("invalid Avro schema")

type avroType struct {
	kind    string
	name    string
	fields  []avroField
	symbols []string
	items   *avroType // array items or map values
	size    int
	union   []*avroType
	// zeroWidth marks types whose binary encoding is empty.
	zeroWidth bool
}

type avroField struct {
	name string
	typ  *avroType
}

type avroParser struct {
	named     map[string]*avroType
	namespace string // of the enclosing named type
}

func parseAvro(def string) (*avroType, error) {
	var v any
	if err := json.Unmarshal([]byte(def), &v); err != nil {
		return nil, err
	}

	p := &avroParser{named: map[string]*avroType{}}

	return p.parse(v, 0)
}

func (p *avroParser) parse(v any, depth int) (*avroType, error) {
	if depth > maxAvroDepth {
		return nil, errAvroSchema
	}

	switch t := v.(type) {
	case string:
		return p.ref(t)
	case []any:
		return p.parseUnion(t, depth)
	case map[string]any:
		return p.parseObject(t, depth)
	}

	return nil, errAvroSchema
}

func isAvroPrimitive(name string) bool {
	switch name {
	case avroNull, avroBoolean, avroInt, avroLong, avroFloat, avroDouble, avroBytes, avroString:
		return true
	}

	return false
}

func (p *avroParser) ref(name string) (*avroType, error) {
	if isAvroPrimitive(name) {
		return &avroType{kind: name, zeroWidth: name == avroNull}, nil
	}

	if t, ok := p.named[fullName(p.namespace, name)]; ok {
		return t, nil
	}

	if t, ok := p.named[name]; ok {
		return t, nil
	}

	return nil, errAvroSchema
}

// fullName qualifies an undotted name with a namespace.
func fullName(namespace, name string) string {
	if namespace == "" || strings.Contains(name, ".") {
		return name
	}

	return namespace + "." + name
}

func (p *avroParser) parseUnion(branches []any, depth int) (*avroType, error) {
	u := &avroType{kind: avroUnion}

	for _, b := range branches {
		t, err := p.parse(b, depth+1)
		if err != nil || t.kind == avroUnion {
			return nil, errAvroSchema
		}

		u.union = append(u.union, t)
	}

	if len(u.union) == 0 {
		return nil, errAvroSchema
	}

	return u, nil
}

func (p *avroParser) parseObject(o map[string]any, depth int) (*avroType, error) {
	kind, ok := o["type"].(string)
	if !ok {
		return p.parse(o["type"], depth+1)
	}

	switch kind {
	case avroArray:
		return p.parseContainer(kind, o["items"], depth)
	case avroMap:
		return p.parseContainer(kind, o["values"], depth)
	case avroRecord, avroEnum, avroFixed:
		return p.parseNamed(kind, o, depth)
	}

	return p.ref(kind)
}

func (p *avroParser) parseContainer(kind string, of any, depth int) (*avroType, error) {
	items, err := p.parse(of, depth+1)
	if err != nil {
		return nil, err
	}

	return &avroType{kind: kind, items: items}, nil
}

func (p *avroParser) parseNamed(kind string, o map[string]any, depth int) (*avroType, error) {
	name, _ := o["name"].(string)
	if name == "" {
		return nil, errAvroSchema
	}

	namespace, ok := o["namespace"].(string)
	if !ok {
		namespace = p.namespace
	}

	t := &avroType{kind: kind, name: fullName(namespace, name)}
	p.named[t.name] = t

	outer := p.namespace
	p.namespace = t.name[:max(strings.LastIndex(t.name, "."), 0)]

	defer func() { p.namespace = outer }()

	switch kind {
	case avroEnum:
		err := t.parseSymbols(o["symbols"])

		return t, err
	case avroFixed:
		size, ok := o["size"].(float64)
		if !ok || size < 0 || size > maxMessageBytes {
			return nil, errAvroSchema
		}

		t.size = int(size)
		t.zeroWidth = t.size == 0

		return t, nil
	}

	if err := p.parseFields(t, o["fields"], depth); err != nil {
		return nil, err
	}

	// Set after the fields, so a self reference counts as taking bytes.
	t.zeroWidth = !slices.ContainsFunc(t.fields, func(f avroField) bool { return !f.typ.zeroWidth })

	return t, nil
}

func (t *avroType) parseSymbols(v any) error {
	list, _ := v.([]any)
	for _, s := range list {
		sym, ok := s.(string)
		if !ok {
			return errAvroSchema
		}

		t.symbols = append(t.symbols, sym)
	}

	if len(t.symbols) == 0 {
		return errAvroSchema
	}

	return nil
}

func (p *avroParser) parseFields(t *avroType, v any, depth int) error {
	list, ok := v.([]any)
	if !ok {
		return errAvroSchema
	}

	for _, f := range list {
		o, _ := f.(map[string]any)

		name, _ := o["name"].(string)
		if name == "" {
			return errAvroSchema
		}

		ft, err := p.parse(o["type"], depth+1)
		if err != nil {
			return err
		}

		t.fields = append(t.fields, avroField{name: name, typ: ft})
	}

	return nil
}

// matchJSON reports whether data is the Avro JSON encoding of t.
func (t *avroType) matchJSON(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return false
	}

	return t.jsonValue(v, 0)
}

func (t *avroType) jsonValue(v any, depth int) bool {
	if depth > maxAvroDepth {
		return false
	}

	switch t.kind {
	case avroRecord:
		return t.jsonRecord(v, depth)
	case avroArray, avroMap:
		return t.jsonContainer(v, depth)
	case avroUnion:
		return t.jsonUnion(v, depth)
	}

	return t.jsonScalar(v)
}

func (t *avroType) jsonScalar(v any) bool {
	switch x := v.(type) {
	case nil:
		return t.kind == avroNull
	case bool:
		return t.kind == avroBoolean
	case json.Number:
		return t.jsonNumber(x)
	case string:
		return t.jsonString(x)
	}

	return false
}

func (t *avroType) jsonNumber(n json.Number) bool {
	switch t.kind {
	case avroFloat, avroDouble:
		return true
	case avroInt:
		i, err := n.Int64()
		return err == nil && i >= math.MinInt32 && i <= math.MaxInt32
	case avroLong:
		_, err := n.Int64()
		return err == nil
	}

	return false
}

func (t *avroType) jsonString(s string) bool {
	switch t.kind {
	case avroString, avroBytes:
		return true
	case avroFixed:
		return len([]rune(s)) == t.size
	case avroEnum:
		return t.hasSymbol(s)
	}

	return false
}

func (t *avroType) hasSymbol(s string) bool {
	for _, sym := range t.symbols {
		if sym == s {
			return true
		}
	}

	return false
}

func (t *avroType) jsonRecord(v any, depth int) bool {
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

func (t *avroType) jsonContainer(v any, depth int) bool {
	var values []any

	switch x := v.(type) {
	case []any:
		if t.kind != avroArray {
			return false
		}

		values = x
	case map[string]any:
		if t.kind != avroMap {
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
func (t *avroType) jsonUnion(v any, depth int) bool {
	o, ok := v.(map[string]any)

	for _, b := range t.union {
		if v == nil && b.kind == avroNull {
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

// matchBinary reports whether data is exactly the Avro binary encoding of t.
func (t *avroType) matchBinary(data []byte) bool {
	r := &avroReader{data: data, work: min(minAvroWork+avroWorkPerByte*len(data), maxAvroWork)}

	return t.binaryValue(r, 0) && len(r.data) == 0
}

type avroReader struct {
	data []byte
	work int // values it may still decode
}

func (r *avroReader) long() (int64, bool) {
	v, n := binary.Varint(r.data)
	if n <= 0 {
		return 0, false
	}

	r.data = r.data[n:]

	return v, true
}

func (r *avroReader) skip(n int64) bool {
	if n < 0 || n > int64(len(r.data)) {
		return false
	}

	r.data = r.data[n:]

	return true
}

func (t *avroType) binaryValue(r *avroReader, depth int) bool {
	r.work--
	if depth > maxAvroDepth || r.work < 0 {
		return false
	}

	switch t.kind {
	case avroRecord:
		return t.binaryRecord(r, depth)
	case avroArray, avroMap:
		return t.binaryBlocks(r, depth)
	case avroUnion:
		i, ok := r.long()

		return ok && i >= 0 && i < int64(len(t.union)) && t.union[i].binaryValue(r, depth+1)
	}

	return t.binaryScalar(r)
}

func (t *avroType) binaryRecord(r *avroReader, depth int) bool {
	for _, f := range t.fields {
		if !f.typ.binaryValue(r, depth+1) {
			return false
		}
	}

	return true
}

func (t *avroType) binaryScalar(r *avroReader) bool {
	switch t.kind {
	case avroNull:
		return true
	case avroBoolean:
		return len(r.data) > 0 && r.data[0] <= 1 && r.skip(1)
	case avroFloat:
		return r.skip(floatBytes)
	case avroDouble:
		return r.skip(doubleBytes)
	case avroFixed:
		return r.skip(int64(t.size))
	}

	return t.binaryVarint(r)
}

// binaryVarint reads the types that start with a zig-zag varint.
func (t *avroType) binaryVarint(r *avroReader) bool {
	v, ok := r.long()
	if !ok {
		return false
	}

	switch t.kind {
	case avroInt:
		return v >= math.MinInt32 && v <= math.MaxInt32
	case avroEnum:
		return v >= 0 && v < int64(len(t.symbols))
	case avroBytes, avroString:
		return r.skip(v)
	}

	return true
}

// binaryBlocks reads array or map blocks up to the zero terminator.
func (t *avroType) binaryBlocks(r *avroReader, depth int) bool {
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
func (t *avroType) countFits(r *avroReader, n int64) bool {
	limit := len(r.data)
	if t.kind == avroArray && t.items.zeroWidth {
		limit = r.work
	}

	return n > 0 && n <= int64(limit)
}

func (t *avroType) binaryItems(r *avroReader, n int64, depth int) bool {
	key := avroType{kind: avroString}

	for range n {
		if t.kind == avroMap && !key.binaryScalar(r) {
			return false
		}

		if !t.items.binaryValue(r, depth+1) {
			return false
		}
	}

	return true
}
