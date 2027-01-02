package armtemplate

import (
	"strconv"
	"strings"
	"unicode"
)

type nodeKind int

const (
	nodeString nodeKind = iota
	nodeNumber
	nodeCall
	nodeProperty
	nodeIndex
)

// node is one parsed template-expression element.
type node struct {
	kind nodeKind
	str  string // string literal, function name or property name
	num  int64
	args []*node // call arguments
	base *node   // object an property/index is read from
	idx  *node   // index expression
}

// parser is a recursive-descent parser for the ARM template expression
// language: string and integer literals, function calls, .property and [index]
// access.
type parser struct {
	src string
	pos int
}

func parseExpr(src string) (*node, error) {
	p := &parser{src: src}

	n, err := p.parsePostfix()
	if err != nil {
		return nil, err
	}

	p.skipSpace()

	if p.pos != len(p.src) {
		return nil, invalid("unexpected character '" + string(p.src[p.pos]) + "' in expression '" + src + "'")
	}

	return n, nil
}

func (p *parser) skipSpace() {
	for p.pos < len(p.src) && unicode.IsSpace(rune(p.src[p.pos])) {
		p.pos++
	}
}

func (p *parser) parsePostfix() (*node, error) {
	n, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}

	for {
		p.skipSpace()

		if p.pos >= len(p.src) {
			return n, nil
		}

		switch p.src[p.pos] {
		case '.':
			p.pos++

			name := p.ident()
			if name == "" {
				return nil, invalid("expected a property name after '.' in expression '" + p.src + "'")
			}

			n = &node{kind: nodeProperty, base: n, str: name}
		case '[':
			p.pos++

			idx, ierr := p.parsePostfix()
			if ierr != nil {
				return nil, ierr
			}

			p.skipSpace()

			if p.pos >= len(p.src) || p.src[p.pos] != ']' {
				return nil, invalid("missing ']' in expression '" + p.src + "'")
			}

			p.pos++
			n = &node{kind: nodeIndex, base: n, idx: idx}
		default:
			return n, nil
		}
	}
}

func (p *parser) parsePrimary() (*node, error) {
	p.skipSpace()

	if p.pos >= len(p.src) {
		return nil, invalid("unexpected end of expression '" + p.src + "'")
	}

	c := p.src[p.pos]

	switch {
	case c == '\'':
		return p.parseString()
	case c == '-' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	case isIdentStart(c):
		return p.parseCall()
	default:
		return nil, invalid("unexpected character '" + string(c) + "' in expression '" + p.src + "'")
	}
}

func (p *parser) parseString() (*node, error) {
	p.pos++ // opening quote

	var b strings.Builder

	for p.pos < len(p.src) {
		c := p.src[p.pos]

		if c != '\'' {
			b.WriteByte(c)

			p.pos++

			continue
		}

		if p.pos+1 < len(p.src) && p.src[p.pos+1] == '\'' {
			b.WriteByte('\'')

			p.pos += 2

			continue
		}

		p.pos++

		return &node{kind: nodeString, str: b.String()}, nil
	}

	return nil, invalid("unterminated string literal in expression '" + p.src + "'")
}

func (p *parser) parseNumber() (*node, error) {
	start := p.pos
	p.pos++

	for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
		p.pos++
	}

	n, err := strconv.ParseInt(p.src[start:p.pos], 10, 64)
	if err != nil {
		return nil, invalid("invalid number '" + p.src[start:p.pos] + "' in expression '" + p.src + "'")
	}

	return &node{kind: nodeNumber, num: n}, nil
}

func (p *parser) parseCall() (*node, error) {
	name := p.ident()

	p.skipSpace()

	if p.pos >= len(p.src) || p.src[p.pos] != '(' {
		return nil, invalid("expected '(' after '" + name + "' in expression '" + p.src + "'")
	}

	p.pos++

	call := &node{kind: nodeCall, str: name}

	p.skipSpace()

	if p.pos < len(p.src) && p.src[p.pos] == ')' {
		p.pos++
		return call, nil
	}

	for {
		arg, err := p.parsePostfix()
		if err != nil {
			return nil, err
		}

		call.args = append(call.args, arg)

		p.skipSpace()

		if p.pos >= len(p.src) {
			return nil, invalid("missing ')' in expression '" + p.src + "'")
		}

		c := p.src[p.pos]
		p.pos++

		if c == ')' {
			return call, nil
		}

		if c != ',' {
			return nil, invalid("expected ',' or ')' in expression '" + p.src + "'")
		}
	}
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func (p *parser) ident() string {
	start := p.pos

	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if !isIdentStart(c) && (c < '0' || c > '9') {
			break
		}

		p.pos++
	}

	return p.src[start:p.pos]
}

// eval evaluates a parsed expression in the context.
func (c *Context) eval(n *node) (any, error) {
	switch n.kind {
	case nodeString:
		return n.str, nil
	case nodeNumber:
		return n.num, nil
	case nodeCall:
		return c.evalCall(n)
	case nodeProperty:
		return c.evalProperty(n)
	case nodeIndex:
		return c.evalIndex(n)
	}

	return nil, invalid("unsupported expression")
}

func (c *Context) evalCall(n *node) (any, error) {
	f, ok := lookupFunc(n.str)
	if ok {
		return f(c, n.args)
	}

	if isListFunc(n.str) {
		return evalListFunc(c, n.str, n.args)
	}

	return nil, invalid("The template function '" + n.str + "' is not valid. Please see https://aka.ms/arm-functions for usage details.")
}

func (c *Context) evalProperty(n *node) (any, error) {
	base, err := c.eval(n.base)
	if err != nil {
		return nil, err
	}

	obj, ok := base.(map[string]any)
	if !ok {
		return nil, invalid("property '" + n.str + "' cannot be read from a value that is not an object")
	}

	v, found := property(obj, n.str)
	if !found {
		return nil, invalid("The language expression property '" + n.str + "' doesn't exist, available properties are '" +
			strings.Join(keysOf(obj), ", ") + "'.")
	}

	return v, nil
}

func (c *Context) evalIndex(n *node) (any, error) {
	base, err := c.eval(n.base)
	if err != nil {
		return nil, err
	}

	idx, err := c.eval(n.idx)
	if err != nil {
		return nil, err
	}

	switch b := base.(type) {
	case []any:
		i, ierr := toInt("index", idx)
		if ierr != nil || i < 0 || i >= int64(len(b)) {
			return nil, invalid("The language expression index " + toStr(idx) + " is out of range for an array of length " +
				strconv.Itoa(len(b)) + ".")
		}

		return b[i], nil
	case map[string]any:
		key, isStr := idx.(string)
		if !isStr {
			return nil, invalid("an object can only be indexed by a string")
		}

		v, found := property(b, key)
		if !found {
			return nil, invalid("The language expression property '" + key + "' doesn't exist, available properties are '" +
				strings.Join(keysOf(b), ", ") + "'.")
		}

		return v, nil
	default:
		return nil, invalid("a value that is not an array or object cannot be indexed")
	}
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	sortStrings(out)

	return out
}

// isExpression reports whether s is a template expression, and returns its
// body. A string starting with "[[" is an escaped literal.
func isExpression(s string) (body string, ok bool) {
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' || strings.HasPrefix(s, "[[") {
		return "", false
	}

	return s[1 : len(s)-1], true
}

// evalValue evaluates every template expression nested in v and returns the
// resulting value. Objects may carry a "copy" array of property loops.
func (c *Context) evalValue(v any) (any, error) {
	switch t := v.(type) {
	case string:
		if body, ok := isExpression(t); ok {
			n, err := parseExpr(body)
			if err != nil {
				return nil, err
			}

			return c.eval(n)
		}

		if strings.HasPrefix(t, "[[") {
			return t[1:], nil
		}

		return t, nil
	case []any:
		out := make([]any, len(t))

		for i, e := range t {
			r, err := c.evalValue(e)
			if err != nil {
				return nil, err
			}

			out[i] = r
		}

		return out, nil
	case map[string]any:
		return c.evalObject(t)
	default:
		return v, nil
	}
}

func (c *Context) evalObject(m map[string]any) (any, error) {
	out := make(map[string]any, len(m))

	for k, e := range m {
		if k == keyCopy {
			continue
		}

		r, err := c.evalValue(e)
		if err != nil {
			return nil, err
		}

		out[k] = r
	}

	if loops, ok := m[keyCopy].([]any); ok {
		if err := c.expandCopy(out, loops); err != nil {
			return nil, err
		}
	} else if raw, present := m[keyCopy]; present {
		r, err := c.evalValue(raw)
		if err != nil {
			return nil, err
		}

		out[keyCopy] = r
	}

	return out, nil
}

// expandCopy evaluates a property copy array ([{name, count, input}]) into
// out: each loop becomes an array property named after the loop.
func (c *Context) expandCopy(out map[string]any, loops []any) error {
	for _, l := range loops {
		loop, ok := l.(map[string]any)
		if !ok {
			return invalid("a copy element must be an object with name, count and input")
		}

		name, _ := loop["name"].(string)
		if name == "" {
			return invalid("a copy element requires a name")
		}

		count, err := c.copyCount(loop["count"])
		if err != nil {
			return err
		}

		items := make([]any, 0, count)

		for i := range count {
			c.pushFrame(name, i)

			item, ierr := c.evalValue(loop["input"])

			c.popFrame()

			if ierr != nil {
				return ierr
			}

			items = append(items, item)
		}

		out[name] = items
	}

	return nil
}

// maxCopyCount is ARM's limit on a copy loop's count for resources,
// properties, variables and outputs.
const maxCopyCount = 800

// copyCount evaluates a copy loop's count expression.
func (c *Context) copyCount(raw any) (int, error) {
	v, err := c.evalValue(raw)
	if err != nil {
		return 0, err
	}

	n, err := toInt("copy", v)
	if err != nil {
		return 0, invalid("the copy count must be an integer")
	}

	if n < 0 {
		return 0, invalid("the copy count must not be negative")
	}

	if n > maxCopyCount {
		return 0, invalid("the copy count must not exceed " + strconv.Itoa(maxCopyCount))
	}

	return int(n), nil
}
