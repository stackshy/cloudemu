package gqlschema

import (
	"fmt"
	"strings"
)

// Definition keywords.
const (
	kwSchema    = "schema"
	kwDirective = "directive"
	kwScalar    = "scalar"
	kwType      = "type"
	kwInterface = "interface"
	kwUnion     = "union"
	kwEnum      = "enum"
	kwInput     = "input"
	kwExtend    = "extend"
)

// Root operation names in a schema block.
const (
	opQuery        = "query"
	opMutation     = "mutation"
	opSubscription = "subscription"
)

// parser is a recursive-descent SDL parser. The first failure is recorded in
// err and every later step becomes a no-op, so callers check err once.
type parser struct {
	lex  *lexer
	cur  token
	src  string
	last int // end offset of the last consumed token
	err  error
}

// Parse parses an SDL document. It checks syntax only; call Validate for
// semantic checks.
func Parse(src string) (*Schema, error) {
	lex := newLexer(src)
	p := &parser{lex: lex, src: lex.src}

	p.bump()

	s := &Schema{}

	for p.err == nil && p.cur.kind != tokEOF {
		p.definition(s)
	}

	if p.err != nil {
		return nil, p.err
	}

	return s, nil
}

func (p *parser) bump() {
	if p.err != nil {
		return
	}

	p.last = p.cur.end

	t, err := p.lex.next()
	if err != nil {
		p.err = err
		p.cur = token{kind: tokEOF, line: t.line, col: t.col}

		return
	}

	p.cur = t
}

func (p *parser) failf(t token, format string, args ...any) {
	if p.err == nil {
		p.err = &SyntaxError{Msg: fmt.Sprintf(format, args...), Line: t.line, Col: t.col}
		p.cur = token{kind: tokEOF, line: t.line, col: t.col}
	}
}

func (p *parser) describe() string {
	if p.cur.kind == tokEOF {
		return "<EOF>"
	}

	return fmt.Sprintf("%q", p.cur.text)
}

func (p *parser) isPunct(s string) bool { return p.cur.kind == tokPunct && p.cur.text == s }

func (p *parser) isKeyword(s string) bool { return p.cur.kind == tokName && p.cur.text == s }

// more reports whether a block still has members before its closing punctuator.
func (p *parser) more(closer string) bool { return p.err == nil && !p.isPunct(closer) }

func (p *parser) skipPunct(s string) bool {
	if p.err != nil || !p.isPunct(s) {
		return false
	}

	p.bump()

	return true
}

func (p *parser) expectPunct(s string) {
	if p.err == nil && !p.isPunct(s) {
		p.failf(p.cur, "Expected %q, found %s", s, p.describe())
	}

	p.bump()
}

func (p *parser) expectName() string {
	if p.err == nil && p.cur.kind != tokName {
		p.failf(p.cur, "Expected Name, found %s", p.describe())
	}

	n := p.cur.text
	p.bump()

	return n
}

func (p *parser) expectKeyword(s string) {
	if p.err == nil && !p.isKeyword(s) {
		p.failf(p.cur, "Expected %q, found %s", s, p.describe())
	}

	p.bump()
}

func unquote(raw string) string {
	if strings.HasPrefix(raw, blockQuote) {
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, blockQuote), blockQuote))
	}

	return strings.Trim(raw, `"`)
}

func (p *parser) description() string {
	if p.err != nil || p.cur.kind != tokString {
		return ""
	}

	d := unquote(p.cur.text)
	p.bump()

	return d
}

func (p *parser) definition(s *Schema) {
	start := p.cur.start
	desc := p.description()

	if p.err != nil {
		return
	}

	if p.cur.kind != tokName {
		p.failf(p.cur, "Unexpected %s", p.describe())

		return
	}

	kw, line, col := p.cur.text, p.cur.line, p.cur.col

	switch kw {
	case kwSchema:
		p.schemaDef(s, start)
	case kwDirective:
		p.directiveDef(s, start)
	case kwScalar, kwType, kwInterface, kwUnion, kwEnum, kwInput:
		def := p.typeDef(kw, desc)

		if p.err != nil {
			return
		}

		def.Source, def.Line, def.Col = p.src[start:p.last], line, col
		s.Definitions = append(s.Definitions, *def)
	case kwExtend:
		p.failf(p.cur, "Type system extensions (extend) are not supported")
	default:
		p.failf(p.cur, "Unexpected %q", kw)
	}
}

func (p *parser) schemaDef(s *Schema, start int) {
	if s.Roots != nil {
		p.failf(p.cur, "There can be only one schema definition")

		return
	}

	p.bump()
	p.directives()
	p.expectPunct("{")

	s.Roots = map[string]string{}

	for p.more("}") {
		opTok := p.cur
		op := p.expectName()

		if op != opQuery && op != opMutation && op != opSubscription {
			p.failf(opTok, "Unknown operation type %q", op)

			return
		}

		p.expectPunct(":")
		s.Roots[op] = p.expectName()
	}

	p.expectPunct("}")
	s.SchemaText = p.src[start:p.last]
}

func (p *parser) directiveDef(s *Schema, start int) {
	p.bump()
	p.expectPunct("@")

	name := p.expectName()

	p.argsDef()

	if p.isKeyword("repeatable") {
		p.bump()
	}

	p.expectKeyword("on")
	p.skipPunct("|")

	for p.err == nil {
		p.expectName()

		if !p.skipPunct("|") {
			break
		}
	}

	s.Directives = append(s.Directives, name)
	s.DirectiveText = append(s.DirectiveText, p.src[start:p.last])
}

func (p *parser) typeDef(kw, desc string) *Definition {
	p.bump()

	def := &Definition{Name: p.expectName(), Description: desc}

	switch kw {
	case kwScalar:
		def.Kind = KindScalar

		p.directives()
	case kwType, kwInterface:
		def.Kind = KindObject

		if kw == kwInterface {
			def.Kind = KindInterface
		}

		p.objectBody(def)
	case kwUnion:
		def.Kind = KindUnion
		p.unionBody(def)
	case kwEnum:
		def.Kind = KindEnum
		p.enumBody(def)
	default:
		def.Kind = KindInputObject
		p.inputBody(def)
	}

	return def
}

func (p *parser) implements(def *Definition) {
	if !p.isKeyword("implements") {
		return
	}

	p.bump()
	p.skipPunct("&")

	for p.err == nil && p.cur.kind == tokName {
		def.Interfaces = append(def.Interfaces, p.cur.text)
		p.bump()
		p.skipPunct("&")
	}
}

func (p *parser) objectBody(def *Definition) {
	p.implements(def)
	p.directives()

	if !p.openGroup("{") {
		return
	}

	for p.more("}") {
		p.description()

		name := p.expectName()
		args := p.argsDef()

		p.expectPunct(":")

		typ := p.typeRef()

		p.directives()

		def.Fields = append(def.Fields, Field{Name: name, Args: args, Type: typ})
	}

	p.expectPunct("}")
}

func (p *parser) inputBody(def *Definition) {
	p.directives()

	if !p.openGroup("{") {
		return
	}

	for p.more("}") {
		a := p.inputValue()
		def.Fields = append(def.Fields, Field{Name: a.Name, Type: a.Type})
	}

	p.expectPunct("}")
}

func (p *parser) unionBody(def *Definition) {
	p.directives()

	if !p.skipPunct("=") {
		return
	}

	p.skipPunct("|")

	for p.err == nil {
		def.Members = append(def.Members, p.expectName())

		if !p.skipPunct("|") {
			return
		}
	}
}

func (p *parser) enumBody(def *Definition) {
	p.directives()

	if !p.openGroup("{") {
		return
	}

	for p.more("}") {
		p.description()
		def.EnumValues = append(def.EnumValues, p.expectName())
		p.directives()
	}

	p.expectPunct("}")
}

func (p *parser) argsDef() []Arg {
	if p.err != nil || !p.isPunct("(") {
		return nil
	}

	p.bump()

	var args []Arg

	for p.more(")") {
		args = append(args, p.inputValue())
	}

	p.expectPunct(")")

	return args
}

func (p *parser) inputValue() Arg {
	p.description()

	name := p.expectName()

	p.expectPunct(":")

	typ := p.typeRef()

	if p.skipPunct("=") {
		p.value()
	}

	p.directives()

	return Arg{Name: name, Type: typ}
}

func (p *parser) typeRef() *TypeRef {
	var t *TypeRef

	if p.skipPunct("[") {
		t = &TypeRef{List: true, Of: p.typeRef()}

		p.expectPunct("]")
	} else {
		t = &TypeRef{Name: p.expectName()}
	}

	t.NonNull = p.skipPunct("!")

	return t
}

func (p *parser) directives() {
	for p.err == nil && p.isPunct("@") {
		p.bump()
		p.expectName()

		if !p.openGroup("(") {
			continue
		}

		for p.more(")") {
			p.namedValue()
		}

		p.expectPunct(")")
	}
}

func (p *parser) openGroup(open string) bool {
	if p.err != nil || !p.isPunct(open) {
		return false
	}

	p.bump()

	return true
}

// namedValue consumes `name: value`.
func (p *parser) namedValue() {
	p.expectName()
	p.expectPunct(":")
	p.value()
}

// value consumes a GraphQL value literal.
func (p *parser) value() {
	switch {
	case p.err != nil:
	case p.cur.kind == tokNumber, p.cur.kind == tokString, p.cur.kind == tokName:
		p.bump()
	case p.isPunct("$"):
		p.bump()
		p.expectName()
	case p.isPunct("["):
		p.bump()

		for p.more("]") {
			p.value()
		}

		p.expectPunct("]")
	case p.isPunct("{"):
		p.bump()

		for p.more("}") {
			p.namedValue()
		}

		p.expectPunct("}")
	default:
		p.failf(p.cur, "Unexpected %s", p.describe())
	}
}
