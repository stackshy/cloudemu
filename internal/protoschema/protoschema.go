// Package protoschema reads the protocol buffer definition of a Pub/Sub schema.
package protoschema

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"text/scanner"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	maxProtoDefinition = 300 << 10
	maxProtoDepth      = 100
	protoMessage       = "message"
	protoOption        = "option"
	protoReserved      = "reserved"
)

var errProtoSchema = errors.New("invalid protocol buffer schema")

// Parse returns the message a protocol buffer schema defines.
// Pub/Sub accepts a single top-level type with no imports. Read the declarations
// needed for decoding and let protodesc resolve references and check the fields.
// https://cloud.google.com/pubsub/docs/schemas
func Parse(def string) (protoreflect.MessageDescriptor, error) {
	if len(def) > maxProtoDefinition {
		return nil, errProtoSchema
	}

	var p protoParser

	p.src.Init(strings.NewReader(def))
	p.src.Error = func(_ *scanner.Scanner, msg string) {
		// Protobuf permits multi-character strings in single quotes and
		// string escapes such as \' in double quotes and \?.
		if msg != "invalid char literal" && msg != "invalid char escape" {
			p.failed = true
		}
	}
	p.next()

	file := p.file()
	if p.failed || len(file.MessageType) != 1 {
		return nil, errProtoSchema
	}

	fd, err := protodesc.NewFile(file, nil)
	if err != nil {
		return nil, err
	}

	return fd.Messages().Get(0), nil
}

type protoParser struct {
	src    scanner.Scanner
	token  string
	depth  int // open message and group bodies
	failed bool
}

func (p *protoParser) next() string {
	prev := p.token

	p.src.Scan()
	p.token = p.src.TokenText()

	return prev
}

func (p *protoParser) accept(s string) bool {
	if p.token != s {
		return false
	}

	p.next()

	return true
}

func (p *protoParser) expect(s string) {
	if !p.accept(s) {
		p.failed = true
	}
}

func (p *protoParser) skipStatement() {
	for p.token != "" && !p.accept(";") {
		p.next()
	}
}

func (p *protoParser) skipBlock() {
	if !p.accept("{") {
		p.failed = true
		return
	}

	depth := 1

	for !p.failed && depth > 0 {
		switch p.next() {
		case "{":
			depth++
			if p.depth+depth > maxProtoDepth {
				p.failed = true
			}
		case "}":
			depth--
		case "":
			p.failed = true
		}
	}
}

func (p *protoParser) qualifiedName() string {
	var name strings.Builder

	if p.accept(".") {
		name.WriteString(".pubsub.")
	}

	name.WriteString(p.next())

	for p.accept(".") {
		name.WriteByte('.')
		name.WriteString(p.next())
	}

	return name.String()
}

func (p *protoParser) number() *int32 {
	sign := ""
	if p.accept("-") {
		sign = "-"
	}

	const bits = 32

	n, err := strconv.ParseInt(sign+p.next(), 0, bits)
	if err != nil {
		p.failed = true
	}

	return proto.Int32(int32(n))
}

func (p *protoParser) file() *descriptorpb.FileDescriptorProto {
	// Keep user-defined types separate from the well-known types that
	// protojson recognizes by their fully qualified names.
	file := &descriptorpb.FileDescriptorProto{Name: proto.String("schema.proto"), Package: proto.String("pubsub")}

	for !p.failed && p.token != "" {
		switch p.next() {
		case "syntax":
			p.expect("=")
			file.Syntax = proto.String(strings.Trim(p.next(), `"'`))
			p.expect(";")
		case "package":
			file.Package = proto.String("pubsub." + p.qualifiedName())
			p.expect(";")
		case protoOption:
			p.skipStatement()
		case protoMessage:
			file.MessageType = append(file.MessageType, p.message())
		case ";":
			continue
		default:
			p.failed = true
		}
	}

	return file
}

func (p *protoParser) message() *descriptorpb.DescriptorProto {
	m := &descriptorpb.DescriptorProto{Name: proto.String(p.next())}
	p.messageBody(m)

	return m
}

func (p *protoParser) messageBody(m *descriptorpb.DescriptorProto) {
	if p.depth >= maxProtoDepth {
		p.failed = true
		return
	}

	p.depth++
	defer func() { p.depth-- }()

	p.expect("{")

	for !p.failed && !p.accept("}") {
		switch {
		case p.accept(protoMessage):
			m.NestedType = append(m.NestedType, p.message())
		case p.accept("enum"):
			m.EnumType = append(m.EnumType, p.enum())
		case p.accept("oneof"):
			p.oneof(m)
		case p.accept("extend"):
			p.qualifiedName()
			p.skipBlock()
		case p.accept(protoOption), p.accept(protoReserved), p.accept("extensions"):
			p.skipStatement()
		case p.accept(";"):
			continue
		default:
			m.Field = append(m.Field, p.field(m))
		}
	}
}

func (p *protoParser) enum() *descriptorpb.EnumDescriptorProto {
	e := &descriptorpb.EnumDescriptorProto{Name: proto.String(p.next())}
	p.expect("{")

	for !p.failed && !p.accept("}") {
		switch {
		case p.accept(protoOption):
			p.enumOption(e)
			continue
		case p.accept(protoReserved):
			p.skipStatement()
			continue
		case p.accept(";"):
			continue
		}

		name := p.next()
		p.expect("=")
		e.Value = append(e.Value, &descriptorpb.EnumValueDescriptorProto{Name: proto.String(name), Number: p.number()})
		p.fieldOptions(nil)
		p.expect(";")
	}

	return e
}

// Only allow_alias changes which enum definitions are valid.
func (p *protoParser) enumOption(e *descriptorpb.EnumDescriptorProto) {
	if p.accept("allow_alias") {
		p.expect("=")
		e.Options = &descriptorpb.EnumOptions{AllowAlias: proto.Bool(p.token == "true")}
	}

	p.skipStatement()
}

func (p *protoParser) oneof(m *descriptorpb.DescriptorProto) {
	n := len(m.OneofDecl)
	if n > math.MaxInt32 {
		p.failed = true
		return
	}

	index := int32(n)

	m.OneofDecl = append(m.OneofDecl, &descriptorpb.OneofDescriptorProto{Name: proto.String(p.next())})
	p.expect("{")

	for !p.failed && !p.accept("}") {
		if p.accept(protoOption) {
			p.skipStatement()
			continue
		}

		if p.accept(";") {
			continue
		}

		f := p.field(m)
		f.OneofIndex = proto.Int32(index)
		m.Field = append(m.Field, f)
	}
}

func (p *protoParser) field(m *descriptorpb.DescriptorProto) *descriptorpb.FieldDescriptorProto {
	label := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL

	switch {
	case p.accept("required"):
		label = descriptorpb.FieldDescriptorProto_LABEL_REQUIRED
	case p.accept("repeated"):
		label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	default:
		p.accept("optional")
	}

	if p.accept("group") {
		return p.group(m, label)
	}

	typ := p.qualifiedName()

	var key, value string

	if typ == "map" && p.accept("<") {
		key = p.qualifiedName()
		p.expect(",")
		value = p.qualifiedName()
		p.expect(">")
	}

	name := p.next()
	if key != "" {
		typ = addMapEntry(m, name, key, value)
		label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	}

	p.expect("=")
	f := protoField(name, typ, p.number())
	f.Label = label.Enum()
	p.fieldOptions(f)
	p.expect(";")

	return f
}

// group reads a proto2 group, which declares a nested message and a field of
// that type named after it in lower case.
func (p *protoParser) group(
	m *descriptorpb.DescriptorProto, label descriptorpb.FieldDescriptorProto_Label,
) *descriptorpb.FieldDescriptorProto {
	name := p.next()
	p.expect("=")

	f := &descriptorpb.FieldDescriptorProto{
		Name:     proto.String(strings.ToLower(name)),
		Number:   p.number(),
		Label:    label.Enum(),
		Type:     descriptorpb.FieldDescriptorProto_TYPE_GROUP.Enum(),
		TypeName: proto.String(name),
	}
	p.fieldOptions(f)

	body := &descriptorpb.DescriptorProto{Name: proto.String(name)}
	p.messageBody(body)
	m.NestedType = append(m.NestedType, body)

	return f
}

// Only json_name changes how an ordinary field is decoded.
func (p *protoParser) fieldOptions(f *descriptorpb.FieldDescriptorProto) {
	if !p.accept("[") {
		return
	}

	for !p.failed && !p.accept("]") {
		switch {
		case p.token == "":
			p.failed = true
		case f != nil && p.accept("json_name"):
			p.expect("=")
			f.JsonName = proto.String(p.stringLiteral())
		default:
			p.next()
		}
	}
}

// stringLiteral reads a string literal, or adjacent ones that form one string.
// The text format has the same literals as a .proto file, so prototext decodes
// the escapes.
func (p *protoParser) stringLiteral() string {
	// A definition may hold tens of thousands of adjacent literals.
	var lit strings.Builder

	lit.WriteString("value: ")
	lit.WriteString(p.next())

	for strings.HasPrefix(p.token, `"`) || strings.HasPrefix(p.token, "'") {
		lit.WriteString(" ")
		lit.WriteString(p.next())
	}

	var s wrapperspb.StringValue
	if err := prototext.Unmarshal([]byte(lit.String()), &s); err != nil {
		p.failed = true
	}

	return s.GetValue()
}

func protoField(name, typ string, number *int32) *descriptorpb.FieldDescriptorProto {
	f := &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Number: number}
	if n, ok := descriptorpb.FieldDescriptorProto_Type_value["TYPE_"+strings.ToUpper(typ)]; ok && typ == strings.ToLower(typ) {
		f.Type = descriptorpb.FieldDescriptorProto_Type(n).Enum()
	} else {
		// protodesc infers message or enum from the referenced type.
		f.TypeName = proto.String(typ)
	}

	return f
}

func addMapEntry(m *descriptorpb.DescriptorProto, name, key, value string) string {
	const valueNumber = 2

	entry := entryName(name)
	m.NestedType = append(m.NestedType, &descriptorpb.DescriptorProto{
		Name:    proto.String(entry),
		Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
		Field: []*descriptorpb.FieldDescriptorProto{
			protoField("key", key, proto.Int32(1)),
			protoField("value", value, proto.Int32(valueNumber)),
		},
	})

	return entry
}

// entryName is the name protoc gives the entry message of a map field: the
// field name in upper camel case, followed by Entry.
func entryName(field string) string {
	parts := strings.Split(field, "_")
	for i := range parts {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}

	return strings.Join(parts, "") + "Entry"
}
