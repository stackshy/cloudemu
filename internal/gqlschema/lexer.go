// Package gqlschema is a small GraphQL SDL (type system) parser and
// validator. It understands the definitions AppSync accepts in a schema:
// schema, scalar, type, interface, union, enum, input and directive
// definitions. It is not an executable-document parser.
package gqlschema

import (
	"fmt"
	"strings"
)

type tokKind int

const (
	tokEOF tokKind = iota
	tokPunct
	tokName
	tokNumber
	tokString
)

const (
	blockQuote  = `"""`
	escapedOpen = `\"""`
	escapeLen   = 2 // a backslash and the character it escapes
	ellipsis    = "..."
	punctuators = "!$&()*:=@[]{|}"
	numberRest  = ".eE+-"
)

type token struct {
	kind       tokKind
	text       string
	start, end int
	line, col  int
}

// SyntaxError reports a lexing or parsing failure with its position.
type SyntaxError struct {
	Msg       string
	Line, Col int
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("Syntax Error: %s (line %d, column %d)", e.Msg, e.Line, e.Col)
}

type lexer struct {
	src       string
	pos       int
	line, col int
}

func newLexer(src string) *lexer {
	return &lexer{src: strings.TrimPrefix(src, "\xef\xbb\xbf"), line: 1, col: 1}
}

func (l *lexer) advance(n int) {
	for i := 0; i < n && l.pos < len(l.src); i++ {
		if l.src[l.pos] == '\n' {
			l.line++
			l.col = 1
		} else {
			l.col++
		}

		l.pos++
	}
}

func (l *lexer) errf(format string, args ...any) *SyntaxError {
	return &SyntaxError{Msg: fmt.Sprintf(format, args...), Line: l.line, Col: l.col}
}

func isNameStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isBlank(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' }

func (l *lexer) skipIgnored() {
	for l.pos < len(l.src) {
		c := l.src[l.pos]

		if isBlank(c) {
			l.advance(1)

			continue
		}

		if c != '#' {
			return
		}

		for l.pos < len(l.src) && l.src[l.pos] != '\n' {
			l.advance(1)
		}
	}
}

// scan advances over the longest run of bytes satisfying ok, starting after
// the first byte, and returns the run's length.
func (l *lexer) scan(ok func(byte) bool) int {
	n := 1
	for l.pos+n < len(l.src) && ok(l.src[l.pos+n]) {
		n++
	}

	return n
}

func (l *lexer) next() (token, error) {
	l.skipIgnored()

	t := token{start: l.pos, line: l.line, col: l.col}
	if l.pos >= len(l.src) {
		t.kind, t.end = tokEOF, l.pos

		return t, nil
	}

	var err error

	c := l.src[l.pos]

	switch {
	case isNameStart(c):
		t.kind = tokName

		l.advance(l.scan(func(b byte) bool { return isNameStart(b) || isDigit(b) }))
	case isDigit(c) || c == '-':
		t.kind = tokNumber

		l.advance(l.scan(func(b byte) bool { return isDigit(b) || strings.IndexByte(numberRest, b) >= 0 }))
	case c == '"':
		t.kind = tokString
		err = l.lexString()
	case strings.HasPrefix(l.src[l.pos:], ellipsis):
		t.kind = tokPunct

		l.advance(len(ellipsis))
	case strings.IndexByte(punctuators, c) >= 0:
		t.kind = tokPunct

		l.advance(1)
	default:
		return t, l.errf("Unexpected character %q", string(c))
	}

	t.end = l.pos
	t.text = l.src[t.start:t.end]

	return t, err
}

func (l *lexer) lexString() error {
	if strings.HasPrefix(l.src[l.pos:], blockQuote) {
		return l.lexBlockString()
	}

	l.advance(1)

	for l.pos < len(l.src) {
		switch l.src[l.pos] {
		case '"':
			l.advance(1)

			return nil
		case '\\':
			l.advance(escapeLen)
		case '\n':
			return l.errf("Unterminated string")
		default:
			l.advance(1)
		}
	}

	return l.errf("Unterminated string")
}

func (l *lexer) lexBlockString() error {
	l.advance(len(blockQuote))

	for l.pos < len(l.src) {
		rest := l.src[l.pos:]

		switch {
		case strings.HasPrefix(rest, escapedOpen):
			l.advance(len(escapedOpen))
		case strings.HasPrefix(rest, blockQuote):
			l.advance(len(blockQuote))

			return nil
		default:
			l.advance(1)
		}
	}

	return l.errf("Unterminated string")
}
