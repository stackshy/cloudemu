package metricmath

// A recursive-descent parser for metric-math expressions. The grammar, from
// loosest to tightest binding:
//
//	or      := and ( ("||" | OR) and )*
//	and     := cmp ( ("&&" | AND) cmp )*
//	cmp     := add ( ("<" | "<=" | ">" | ">=" | "==" | "!=") add )*
//	add     := mul ( ("+" | "-") mul )*
//	mul     := unary ( ("*" | "/") unary )*
//	unary   := "-" unary | pow
//	pow     := primary ( "^" unary )?
//	primary := number | string | "[" list "]" | NAME "(" list ")" | NAME | "(" or ")"
//
// ANOMALY_DETECTION_BAND(id[, k]) is accepted only as the whole expression.

import (
	"errors"
	"fmt"
	"strconv"
)

// errMathParse marks a malformed expression.
var errMathParse = errors.New("malformed metric math expression")

// parseExpression parses expr into a tree.
func parseExpression(expr string) (node, error) {
	tokens := tokenizeMath(expr)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("%w: the expression is empty", errMathParse)
	}

	if band, isBand := parseBand(tokens); isBand {
		return band, nil
	}

	p := &mathParser{tokens: tokens}

	n, err := p.parseOr()
	if err != nil {
		return nil, err
	}

	if !p.atEnd() {
		return nil, fmt.Errorf("%w: unexpected %s", errMathParse, describeToken(p.tokens[p.pos]))
	}

	return n, nil
}

// Token kinds that are not a single operator character.
const (
	tokNumber  = 'n'
	tokIdent   = 'i'
	tokString  = 's'
	tokLE      = 'l'
	tokGE      = 'g'
	tokEQ      = 'e'
	tokNE      = 'q'
	tokAnd     = '&'
	tokOr      = '|'
	tokInvalid = '?'
)

// mathToken is one lexical unit of an expression.
type mathToken struct {
	kind  byte
	num   float64
	ident string // identifier name, or string literal content
}

func describeToken(t mathToken) string {
	switch t.kind {
	case tokNumber:
		return "number " + strconv.FormatFloat(t.num, 'g', -1, 64)
	case tokIdent:
		return "name '" + t.ident + "'"
	case tokString:
		return "string '" + t.ident + "'"
	case tokInvalid:
		return "character"
	default:
		return "token '" + tokenText(t.kind) + "'"
	}
}

func tokenText(kind byte) string {
	switch kind {
	case tokLE:
		return opLE
	case tokGE:
		return opGE
	case tokEQ:
		return opEQ
	case tokNE:
		return opNE
	case tokAnd:
		return opAnd
	case tokOr:
		return opOr
	default:
		return string(kind)
	}
}

func tokenizeMath(expr string) []mathToken {
	var tokens []mathToken

	for i := 0; i < len(expr); {
		c := expr[i]

		switch {
		case isSpace(c):
			i++
		case c == '\'' || c == '"':
			tok, next := lexString(expr, i)
			tokens = append(tokens, tok)
			i = next
		case isNumberStart(c):
			tok, next := lexNumber(expr, i)
			tokens = append(tokens, tok)
			i = next
		case isIdentStart(c):
			tok, next := lexIdent(expr, i)
			tokens = append(tokens, tok)
			i = next
		default:
			tok, next := lexOperator(expr, i)
			tokens = append(tokens, tok)
			i = next
		}
	}

	return tokens
}

// lexOperator reads one operator, paren, bracket or comma. Anything else
// gives an invalid token the parser rejects.
func lexOperator(expr string, i int) (tok mathToken, next int) {
	c := expr[i]

	if kind, ok := twoCharKind(expr[i:]); ok {
		return mathToken{kind: kind}, i + twoCharLen
	}

	if isOperatorChar(c) {
		return mathToken{kind: c}, i + 1
	}

	return mathToken{kind: tokInvalid}, i + 1
}

// twoCharLen is the length of the operators written with two characters.
const twoCharLen = 2

// twoCharKind returns the token kind of an operator that s starts with.
func twoCharKind(s string) (byte, bool) {
	if len(s) < twoCharLen {
		return 0, false
	}

	switch s[:twoCharLen] {
	case opLE:
		return tokLE, true
	case opGE:
		return tokGE, true
	case opEQ:
		return tokEQ, true
	case opNE:
		return tokNE, true
	case opAnd:
		return tokAnd, true
	case opOr:
		return tokOr, true
	}

	return 0, false
}

// lexString reads a quoted string. A backslash before the quote character
// gives the quote. Any other backslash is kept, so the SEARCH syntax can
// use \( and \) inside a quoted term.
func lexString(expr string, start int) (tok mathToken, next int) {
	quote := expr[start]
	out := make([]byte, 0, len(expr)-start)

	for i := start + 1; i < len(expr); i++ {
		c := expr[i]

		switch {
		case c == quote:
			return mathToken{kind: tokString, ident: string(out)}, i + 1
		case c == '\\' && i+1 < len(expr):
			if expr[i+1] != quote {
				out = append(out, c)
			}

			i++

			out = append(out, expr[i])
		default:
			out = append(out, c)
		}
	}

	return mathToken{kind: tokInvalid}, len(expr)
}

func lexNumber(expr string, start int) (tok mathToken, next int) {
	i := start
	for i < len(expr) && isNumberStart(expr[i]) {
		i++
	}

	val, err := strconv.ParseFloat(expr[start:i], 64)
	if err != nil {
		return mathToken{kind: tokInvalid}, i
	}

	return mathToken{kind: tokNumber, num: val}, i
}

func lexIdent(expr string, start int) (tok mathToken, next int) {
	i := start
	for i < len(expr) && isIdentPart(expr[i]) {
		i++
	}

	name := expr[start:i]

	switch name {
	case "AND":
		return mathToken{kind: tokAnd}, i
	case "OR":
		return mathToken{kind: tokOr}, i
	}

	return mathToken{kind: tokIdent, ident: name}, i
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
func isOperatorChar(c byte) bool {
	switch c {
	case '+', '-', '*', '/', '^', '(', ')', '[', ']', ',', '<', '>':
		return true
	}

	return false
}
func isDigit(c byte) bool       { return c >= '0' && c <= '9' }
func isNumberStart(c byte) bool { return isDigit(c) || c == '.' }
func isIdentStart(c byte) bool  { return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isIdentPart(c byte) bool   { return isIdentStart(c) || isDigit(c) }

// mathParser is a recursive-descent parser over a token slice.
type mathParser struct {
	tokens []mathToken
	pos    int
}

func (p *mathParser) atEnd() bool { return p.pos >= len(p.tokens) }

func (p *mathParser) peek() (mathToken, bool) {
	if p.atEnd() {
		return mathToken{}, false
	}

	return p.tokens[p.pos], true
}

// accept consumes the next token when its kind is one of kinds.
func (p *mathParser) accept(kinds ...byte) (mathToken, bool) {
	tok, ok := p.peek()
	if !ok {
		return mathToken{}, false
	}

	for _, k := range kinds {
		if tok.kind == k {
			p.pos++
			return tok, true
		}
	}

	return mathToken{}, false
}

func (p *mathParser) expect(kind byte) error {
	if _, ok := p.accept(kind); ok {
		return nil
	}

	if tok, ok := p.peek(); ok {
		return fmt.Errorf("%w: expected '%s' but found %s", errMathParse, tokenText(kind), describeToken(tok))
	}

	return fmt.Errorf("%w: expected '%s' but the expression ends", errMathParse, tokenText(kind))
}

// parseLevel parses a left-associative binary level.
func (p *mathParser) parseLevel(next func() (node, error), ops ...byte) (node, error) {
	n, err := next()
	if err != nil {
		return nil, err
	}

	for {
		tok, ok := p.accept(ops...)
		if !ok {
			return n, nil
		}

		right, rerr := next()
		if rerr != nil {
			return nil, rerr
		}

		n = binaryNode{op: tokenText(tok.kind), left: n, right: right}
	}
}

func (p *mathParser) parseOr() (node, error) { return p.parseLevel(p.parseAnd, tokOr) }
func (p *mathParser) parseAnd() (node, error) {
	return p.parseLevel(p.parseCmp, tokAnd)
}

func (p *mathParser) parseCmp() (node, error) {
	return p.parseLevel(p.parseAdd, '<', '>', tokLE, tokGE, tokEQ, tokNE)
}
func (p *mathParser) parseAdd() (node, error) { return p.parseLevel(p.parseMul, '+', '-') }
func (p *mathParser) parseMul() (node, error) { return p.parseLevel(p.parseUnary, '*', '/') }

func (p *mathParser) parseUnary() (node, error) {
	if _, ok := p.accept('-'); ok {
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}

		return negNode{operand: operand}, nil
	}

	return p.parsePow()
}

// parsePow is right associative: 2^3^2 is 2^(3^2).
func (p *mathParser) parsePow() (node, error) {
	base, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}

	if _, ok := p.accept('^'); !ok {
		return base, nil
	}

	exp, err := p.parseUnary()
	if err != nil {
		return nil, err
	}

	return binaryNode{op: "^", left: base, right: exp}, nil
}

func (p *mathParser) parsePrimary() (node, error) {
	tok, ok := p.peek()
	if !ok {
		return nil, fmt.Errorf("%w: the expression ends early", errMathParse)
	}

	p.pos++

	switch tok.kind {
	case tokNumber:
		return numberNode{val: tok.num}, nil
	case tokString:
		return stringNode{val: tok.ident}, nil
	case tokIdent:
		return p.parseName(tok.ident)
	case '(':
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}

		return inner, p.expect(')')
	case '[':
		elems, err := p.parseList(']')
		if err != nil {
			return nil, err
		}

		return arrayNode{elems: elems}, nil
	default:
		p.pos--
		return nil, fmt.Errorf("%w: unexpected %s", errMathParse, describeToken(tok))
	}
}

// parseName reads a function call, a keyword or a reference to an entry Id.
func (p *mathParser) parseName(name string) (node, error) {
	if _, ok := p.accept('('); ok {
		args, err := p.parseList(')')
		if err != nil {
			return nil, err
		}

		return callNode{name: name, args: args}, nil
	}

	if isKeyword(name) {
		return keywordNode{name: name}, nil
	}

	return refNode{id: name}, nil
}

// parseList reads comma separated expressions up to the closing token.
func (p *mathParser) parseList(closing byte) ([]node, error) {
	if _, ok := p.accept(closing); ok {
		return nil, nil
	}

	var out []node

	for {
		n, err := p.parseOr()
		if err != nil {
			return nil, err
		}

		out = append(out, n)

		if _, ok := p.accept(','); ok {
			continue
		}

		return out, p.expect(closing)
	}
}

// isKeyword reports whether a bare name is a function argument keyword and
// not a reference. Entry Ids start with a lowercase letter.
func isKeyword(name string) bool {
	switch name {
	case kwRepeat, kwLinear, kwAsc, kwDesc, fnAvg, fnMin, fnMax, fnSum:
		return true
	}

	return false
}

// bandFunction is the metric-math function that returns an anomaly band.
const bandFunction = "ANOMALY_DETECTION_BAND"

// defaultBandWidth is the number of standard deviations when the call
// leaves it out.
const defaultBandWidth = 2

// Token counts of the two band call forms: F ( id ) and F ( id , k ).
const (
	bandCallTokens      = 4
	bandCallTokensWithK = 6
)

// isBandCall reports whether t starts ANOMALY_DETECTION_BAND(id and ends
// with a closing parenthesis.
func isBandCall(t []mathToken) bool {
	return t[0].kind == tokIdent && t[0].ident == bandFunction && t[1].kind == '(' && t[2].kind == tokIdent && t[len(t)-1].kind == ')'
}

// parseBand matches ANOMALY_DETECTION_BAND(id) and ANOMALY_DETECTION_BAND(id, k).
func parseBand(t []mathToken) (bandNode, bool) {
	if len(t) != bandCallTokens && len(t) != bandCallTokensWithK {
		return bandNode{}, false
	}

	if !isBandCall(t) {
		return bandNode{}, false
	}

	n := bandNode{input: t[2].ident, k: defaultBandWidth}

	if len(t) == bandCallTokensWithK {
		if t[3].kind != ',' || t[4].kind != tokNumber {
			return bandNode{}, false
		}

		n.k = t[4].num
	}

	return n, true
}
