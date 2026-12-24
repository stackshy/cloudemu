package cloudlogging

import (
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
)

// maxFilterLength is the documented limit of a Logging query.
const maxFilterLength = 20000

// node is one node of a parsed Logging query.
type node interface {
	match(e *record) bool
}

type andNode []node

type orNode []node

type notNode struct{ n node }

// globalNode is a bare search term: it matches any string field.
type globalNode struct{ term string }

// compareNode is "field op value".
type compareNode struct {
	path  []string
	op    string
	value string
	re    *regexp.Regexp
}

// funcNode is a built-in function call such as log_id("x").
type funcNode struct {
	name string
	args []string
}

type tokenKind int

const (
	tokWord tokenKind = iota
	tokString
	tokOp
	tokLParen
	tokRParen
	tokComma
	tokMinus
)

type token struct {
	kind tokenKind
	text string
	pos  int
}

func syntaxError(pos int, format string, args ...any) error {
	return errors.Newf(errors.InvalidArgument,
		"Unparseable filter: syntax error at column %d, "+format, append([]any{pos + 1}, args...)...)
}

// lex splits a query into tokens, dropping "--" comments.
func lex(q string) ([]token, error) {
	var out []token

	for i := 0; i < len(q); {
		switch {
		case strings.ContainsRune(spaces, rune(q[i])):
			i++
		case strings.HasPrefix(q[i:], "--"):
			i = skipLine(q, i)
		case q[i] == '"':
			t, next, err := lexString(q, i)
			if err != nil {
				return nil, err
			}

			out, i = append(out, t), next
		default:
			t, next := lexSymbol(q, i)
			out, i = append(out, t), next
		}
	}

	return out, nil
}

func skipLine(q string, i int) int {
	if end := strings.IndexByte(q[i:], '\n'); end >= 0 {
		return i + end
	}

	return len(q)
}

func lexString(q string, start int) (token, int, error) {
	var b strings.Builder

	for i := start + 1; i < len(q); i++ {
		switch q[i] {
		case '"':
			return token{tokString, b.String(), start}, i + 1, nil
		case '\\':
			if i+1 < len(q) && (q[i+1] == '"' || q[i+1] == '\\') {
				i++
			}
		}

		b.WriteByte(q[i])
	}

	return token{}, 0, syntaxError(start, "unterminated string")
}

// operators are tried longest first.
func operators() []string {
	return []string{opGE, opLE, opNotEqual, opMatch, opNotMatch, opEqual, ">", "<", ":"}
}

const (
	spaces      = " \t\r\n"
	punctuation = "()=<>:,\"" + spaces
)

func lexSymbol(q string, i int) (t token, next int) {
	if kind, ok := punctuationKind(q[i]); ok {
		return token{kind, q[i : i+1], i}, i + 1
	}

	for _, op := range operators() {
		if strings.HasPrefix(q[i:], op) {
			return token{tokOp, op, i}, i + len(op)
		}
	}

	if q[i] == '-' && i+1 < len(q) && !isDigit(q[i+1]) {
		return token{tokMinus, "-", i}, i + 1
	}

	return lexWord(q, i)
}

func punctuationKind(c byte) (tokenKind, bool) {
	switch c {
	case '(':
		return tokLParen, true
	case ')':
		return tokRParen, true
	case ',':
		return tokComma, true
	default:
		return tokWord, false
	}
}

func lexWord(q string, i int) (t token, next int) {
	j := i + 1
	for j < len(q) && !strings.ContainsRune(punctuation, rune(q[j])) && q[j] != '!' {
		// A quoted path component (labels."a/b") stays one word.
		if q[j] == '.' && j+1 < len(q) && q[j+1] == '"' {
			if end := strings.IndexByte(q[j+2:], '"'); end >= 0 {
				j += end + len(`."`) + 1
				continue
			}
		}

		j++
	}

	return token{tokWord, q[i:j], i}, j
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

type parser struct {
	toks []token
	pos  int
	end  int
}

// parseFilter parses a Logging query. An empty query yields a nil node, which
// matches everything.
func parseFilter(q string) (node, error) {
	if len(q) > maxFilterLength {
		return nil, errors.Newf(errors.InvalidArgument, "filter exceeds %d characters", maxFilterLength)
	}

	toks, err := lex(q)
	if err != nil {
		return nil, err
	}

	if len(toks) == 0 {
		return nil, nil
	}

	p := &parser{toks: toks, end: len(q)}

	n, err := p.and()
	if err != nil {
		return nil, err
	}

	if p.pos < len(p.toks) {
		return nil, syntaxError(p.toks[p.pos].pos, "unexpected %q", p.toks[p.pos].text)
	}

	return n, nil
}

func (p *parser) peek() (token, bool) {
	if p.pos >= len(p.toks) {
		return token{pos: p.end}, false
	}

	return p.toks[p.pos], true
}

func (p *parser) keyword(word string) bool {
	t, ok := p.peek()
	if ok && t.kind == tokWord && t.text == word {
		p.pos++
		return true
	}

	return false
}

// and parses the lowest precedence level: OR groups joined by AND, written out
// or implied by adjacency.
func (p *parser) and() (node, error) {
	var out andNode

	for {
		n, err := p.or()
		if err != nil {
			return nil, err
		}

		out = append(out, n)

		if p.keyword("AND") {
			continue
		}

		if t, ok := p.peek(); !ok || t.kind == tokRParen {
			break
		}
	}

	if len(out) == 1 {
		return out[0], nil
	}

	return out, nil
}

func (p *parser) or() (node, error) {
	var out orNode

	for {
		n, err := p.unary()
		if err != nil {
			return nil, err
		}

		out = append(out, n)

		if !p.keyword("OR") {
			break
		}
	}

	if len(out) == 1 {
		return out[0], nil
	}

	return out, nil
}

func (p *parser) unary() (node, error) {
	t, ok := p.peek()
	if ok && (t.kind == tokMinus || t.kind == tokWord && t.text == "NOT") {
		p.pos++

		n, err := p.unary()
		if err != nil {
			return nil, err
		}

		return notNode{n}, nil
	}

	return p.primary()
}

func (p *parser) primary() (node, error) {
	t, ok := p.peek()
	if !ok {
		return nil, syntaxError(t.pos, "unexpected end of filter")
	}

	p.pos++

	switch t.kind {
	case tokLParen:
		n, err := p.and()
		if err != nil {
			return nil, err
		}

		return n, p.expectRParen()
	case tokString, tokWord:
		return p.term(t)
	case tokOp, tokRParen, tokComma, tokMinus:
	}

	return nil, syntaxError(t.pos, "unexpected %q", t.text)
}

func (p *parser) expectRParen() error {
	t, ok := p.peek()
	if !ok || t.kind != tokRParen {
		return syntaxError(t.pos, "expected \")\"")
	}

	p.pos++

	return nil
}

// term parses what starts with a word or string: a function call, a
// comparison, or a global search term.
func (p *parser) term(t token) (node, error) {
	if t.kind == tokWord && (t.text == "AND" || t.text == "OR") {
		return nil, syntaxError(t.pos, "unexpected %q", t.text)
	}

	next, ok := p.peek()

	switch {
	case ok && next.kind == tokLParen && t.kind == tokWord:
		return p.call(t)
	case ok && next.kind == tokOp:
		p.pos++

		path, err := fieldPath(t)
		if err != nil {
			return nil, err
		}

		return p.values(path, next.text)
	default:
		return globalNode{term: t.text}, nil
	}
}

// values parses the right hand side of a comparison, which may be a
// parenthesized OR/AND list applied element by element.
func (p *parser) values(path []string, op string) (node, error) {
	t, ok := p.peek()
	if !ok {
		return nil, syntaxError(t.pos, "expected a value after %q", op)
	}

	p.pos++

	switch t.kind {
	case tokString, tokWord:
		return newCompare(path, op, t)
	case tokMinus:
		v, ok := p.peek()
		if !ok {
			return nil, syntaxError(t.pos, "expected a value after %q", op)
		}

		p.pos++
		v.text = "-" + v.text

		return newCompare(path, op, v)
	case tokLParen:
		return p.valueList(path, op)
	case tokOp, tokRParen, tokComma:
	}

	return nil, syntaxError(t.pos, "expected a value after %q", op)
}

func (p *parser) valueList(path []string, op string) (node, error) {
	var (
		items []node
		isAnd bool
	)

	for {
		negate := p.keyword("NOT")

		n, err := p.values(path, op)
		if err != nil {
			return nil, err
		}

		if negate {
			n = notNode{n}
		}

		items = append(items, n)

		if p.keyword("AND") {
			isAnd = true
			continue
		}

		if !p.keyword("OR") {
			break
		}
	}

	if isAnd {
		return andNode(items), p.expectRParen()
	}

	return orNode(items), p.expectRParen()
}

func (p *parser) call(name token) (node, error) {
	p.pos++

	fn := funcNode{name: strings.ToLower(name.text)}

	for {
		t, ok := p.peek()
		if !ok {
			return nil, syntaxError(t.pos, "expected \")\"")
		}

		p.pos++

		switch t.kind {
		case tokRParen:
			return fn, fn.validate(name.pos)
		case tokString, tokWord:
			fn.args = append(fn.args, t.text)
		case tokComma:
		case tokOp, tokLParen, tokMinus:
			return nil, syntaxError(t.pos, "unexpected %q", t.text)
		}
	}
}

// fieldPath splits a dotted field name, honoring quoted components.
func fieldPath(t token) ([]string, error) {
	if t.kind == tokString {
		return nil, syntaxError(t.pos, "a field name cannot be quoted")
	}

	var (
		out    []string
		cur    strings.Builder
		quoted bool
	)

	for _, c := range t.text {
		switch {
		case c == '"':
			quoted = !quoted
		case c == '.' && !quoted:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(c)
		}
	}

	out = append(out, cur.String())

	if !knownField(out[0]) {
		return nil, errors.Newf(errors.InvalidArgument, "Field not found: %q", out[0])
	}

	return out, nil
}

func newCompare(path []string, op string, v token) (node, error) {
	c := compareNode{path: path, op: op, value: v.text}

	if op == opMatch || op == opNotMatch {
		re, err := regexp.Compile(v.text)
		if err != nil {
			return nil, errors.Newf(errors.InvalidArgument, "invalid regular expression %q: %v", v.text, err)
		}

		c.re = re

		return c, nil
	}

	err := c.validate()

	return c, err
}
