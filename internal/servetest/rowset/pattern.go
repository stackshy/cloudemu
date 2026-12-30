package rowset

import (
	"regexp"
	"slices"
	"strings"
)

// Pattern matches the name of a test the way go test does for -run and -skip:
// alternatives at the top level split on '|', path elements on '/', neither
// inside (...) or [...]; each element is an unanchored regexp for one level of
// the name.
type Pattern [][]*regexp.Regexp

// Compile parses a -run or -skip pattern. The empty one has no alternative.
func Compile(pattern string) (Pattern, error) {
	if pattern == "" {
		return nil, nil
	}

	var p Pattern

	for _, alt := range splitTop(pattern, '|') {
		var elems []*regexp.Regexp

		for _, e := range splitTop(alt, '/') {
			re, err := regexp.Compile(strings.ReplaceAll(e, " ", "_"))
			if err != nil {
				return nil, err
			}

			elems = append(elems, re)
		}

		p = append(p, elems)
	}

	return p, nil
}

// Selects reports whether -run with the pattern runs the test. A path shorter
// than the pattern still runs, since its subtests may match.
func (p Pattern) Selects(path []string) bool {
	return len(p) == 0 || slices.ContainsFunc(p, func(alt []*regexp.Regexp) bool { return matchPath(alt, path) })
}

// LeavesOut reports whether -skip with the pattern leaves the test out: an
// alternative matches it or a test above it.
func (p Pattern) LeavesOut(path []string) bool {
	return slices.ContainsFunc(p, func(alt []*regexp.Regexp) bool { return len(alt) <= len(path) && matchPath(alt, path) })
}

func matchPath(elems []*regexp.Regexp, path []string) bool {
	for i, name := range path {
		if i >= len(elems) {
			break
		}

		if !elems[i].MatchString(name) {
			return false
		}
	}

	return true
}

// splitTop splits s on sep where sep is not inside (...) or [...] and not
// escaped, like the testing package's own split of -run.
func splitTop(s string, sep byte) []string {
	var (
		out   []string
		n     nesting
		start int
	)

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == sep && n.top():
			out = append(out, s[start:i])
			start = i + 1
		default:
			n.step(c)
		}
	}

	return append(out, s[start:])
}

// nesting tracks the brackets and parentheses splitTop is inside.
type nesting struct{ brackets, parens int }

func (n *nesting) step(c byte) {
	switch c {
	case '[':
		n.brackets++
	case ']':
		n.brackets = max(n.brackets-1, 0)
	case '(':
		if n.brackets == 0 {
			n.parens++
		}
	case ')':
		if n.brackets == 0 {
			n.parens--
		}
	}
}

func (n nesting) top() bool { return n.brackets == 0 && n.parens == 0 }
