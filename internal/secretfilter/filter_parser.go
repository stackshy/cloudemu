// Package secretfilter evaluates Secret Manager list filters.
package secretfilter

import (
	"errors"
	"strings"
)

// The grammar follows https://cloud.google.com/secret-manager/docs/filtering:
// comparisons combined by NOT (or "-"), OR, AND and parentheses, where OR binds
// tighter than AND and a space means AND. A comparison may take a group of
// values, as in "state:(ENABLED OR DISABLED)".

const (
	wordAnd = "AND"
	wordOr  = "OR"
	wordNot = "NOT"

	maxFilterLen   = 2048
	maxFilterDepth = 32

	// fieldStop ends a field name or keyword, valueStop an unquoted value.
	fieldStop = " \t\r\n()=!<>:\"'"
	valueStop = " \t\r\n()"
	spaces    = " \t\r\n"
)

var errFilter = errors.New("invalid list filter expression")

// predicate reports whether a normalized resource matches.
type predicate func(map[string]any) bool

type filterParser struct {
	src   string
	pos   int
	depth int
}

// Compile compiles a list filter. An empty filter matches everything.
func Compile(filter string) (func(map[string]any) bool, error) {
	if len(filter) > maxFilterLen {
		return nil, errFilter
	}

	p := &filterParser{src: filter}

	p.skipSpace()

	if p.done() {
		return func(map[string]any) bool { return true }, nil
	}

	match, err := p.parseAnd()
	if err != nil {
		return nil, err
	}

	if !p.done() {
		return nil, errFilter
	}

	return func(m map[string]any) bool { return match(lowerMap(m)) }, nil
}

func (p *filterParser) done() bool { return p.pos >= len(p.src) }

func (p *filterParser) skipSpace() {
	for !p.done() && strings.IndexByte(spaces, p.src[p.pos]) >= 0 {
		p.pos++
	}
}

// eat consumes the byte c after optional space.
func (p *filterParser) eat(c byte) bool {
	p.skipSpace()

	if p.done() || p.src[p.pos] != c {
		return false
	}

	p.pos++

	return true
}

// keyword consumes kw when it is the next whole word.
func (p *filterParser) keyword(kw string) bool {
	p.skipSpace()

	rest, ok := strings.CutPrefix(p.src[p.pos:], kw)
	if !ok || (rest != "" && strings.IndexByte(spaces+"(", rest[0]) < 0) {
		return false
	}

	p.pos += len(kw)

	return true
}

// atEnd reports the end of the current group.
func (p *filterParser) atEnd() bool {
	p.skipSpace()

	return p.done() || p.src[p.pos] == ')'
}

func (p *filterParser) parseAnd() (predicate, error) {
	var terms []predicate

	for {
		if len(terms) > 0 {
			p.keyword(wordAnd)
		}

		term, err := p.parseOr()
		if err != nil {
			return nil, err
		}

		terms = append(terms, term)

		if p.atEnd() {
			return allOf(terms), nil
		}
	}
}

func (p *filterParser) parseOr() (predicate, error) {
	var terms []predicate

	for {
		term, err := p.parseNot()
		if err != nil {
			return nil, err
		}

		terms = append(terms, term)

		if !p.keyword(wordOr) {
			return anyOf(terms), nil
		}
	}
}

func (p *filterParser) parseNot() (predicate, error) {
	if !p.keyword(wordNot) && !p.eat('-') {
		return p.parsePrimary()
	}

	p.depth++
	if p.depth > maxFilterDepth {
		return nil, errFilter
	}

	inner, err := p.parseNot()
	if err != nil {
		return nil, err
	}

	p.depth--

	return func(m map[string]any) bool { return !inner(m) }, nil
}

func (p *filterParser) parsePrimary() (predicate, error) {
	if !p.eat('(') {
		return p.parseComparison()
	}

	p.depth++
	if p.depth > maxFilterDepth {
		return nil, errFilter
	}

	inner, err := p.parseAnd()
	if err != nil {
		return nil, err
	}

	p.depth--

	if !p.eat(')') {
		return nil, errFilter
	}

	return inner, nil
}

// word consumes bytes up to one in stop.
func (p *filterParser) word(stop string) string {
	start := p.pos

	for !p.done() && strings.IndexByte(stop, p.src[p.pos]) < 0 {
		p.pos++
	}

	return p.src[start:p.pos]
}

func (p *filterParser) operator() string {
	p.skipSpace()

	for _, op := range []string{opNe, opLe, opGe, opEq, opLt, opGt, opHas} {
		if strings.HasPrefix(p.src[p.pos:], op) {
			p.pos += len(op)
			return op
		}
	}

	return ""
}

func (p *filterParser) parseComparison() (predicate, error) {
	p.skipSpace()

	field := p.word(fieldStop)

	op := p.operator()
	if field == "" || field == wordAnd || field == wordOr || op == "" {
		return nil, errFilter
	}

	path := strings.Split(strings.ToLower(field), ".")

	if !p.eat('(') {
		value, err := p.value()
		if err != nil {
			return nil, err
		}

		return comparison(path, op, value), nil
	}

	return p.valueGroup(path, op)
}

// valueGroup reads "(a OR b)" or "(a b)" after "field op".
func (p *filterParser) valueGroup(path []string, op string) (predicate, error) {
	var and, or []predicate

	for !p.eat(')') {
		switch {
		case len(or) > 0 && p.keyword(wordOr):
		case len(or) > 0:
			p.keyword(wordAnd)

			and, or = append(and, anyOf(or)), nil
		}

		value, err := p.value()
		if err != nil {
			return nil, err
		}

		or = append(or, comparison(path, op, value))
	}

	if len(or) == 0 {
		return nil, errFilter
	}

	return allOf(append(and, anyOf(or))), nil
}

// value reads a quoted string (with backslash escapes) or a bare word, lower-cased.
func (p *filterParser) value() (string, error) {
	p.skipSpace()

	if p.done() {
		return "", errFilter
	}

	quote := p.src[p.pos]
	if quote != '"' && quote != '\'' {
		v := p.word(valueStop)
		if v == "" {
			return "", errFilter
		}

		return strings.ToLower(v), nil
	}

	var out strings.Builder

	for p.pos++; !p.done(); p.pos++ {
		switch c := p.src[p.pos]; {
		case c == quote:
			p.pos++
			return strings.ToLower(out.String()), nil
		case c == '\\' && p.pos+1 < len(p.src):
			p.pos++
			out.WriteByte(p.src[p.pos])
		default:
			out.WriteByte(c)
		}
	}

	return "", errFilter
}

func allOf(terms []predicate) predicate {
	return func(m map[string]any) bool {
		for _, t := range terms {
			if !t(m) {
				return false
			}
		}

		return true
	}
}

func anyOf(terms []predicate) predicate {
	return func(m map[string]any) bool {
		for _, t := range terms {
			if t(m) {
				return true
			}
		}

		return false
	}
}
