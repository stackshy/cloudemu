package monitoring

import (
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	opEq  = "="
	opNe  = "!="
	opHas = ":"

	keyMetricType     = "metric.type"
	keyResourceType   = "resource.type"
	keyMetricLabels   = "metric.labels."
	keyResourceLabels = "resource.labels."

	fnStartsWith   = "starts_with"
	fnEndsWith     = "ends_with"
	fnHasSubstring = "has_substring"
	fnOneOf        = "one_of"
	fnRegex        = "monitoring.regex.full_match"

	maxOneOf = 100
)

// clause is one "key op value" term of a Cloud Monitoring filter. fn names the
// value function (starts_with, one_of, ...), empty for a literal.
type clause struct {
	key    string
	op     string
	fn     string
	values []string
	re     *regexp.Regexp
}

func (c *clause) matches(v string) bool {
	var hit bool

	switch {
	case c.re != nil:
		hit = c.re.MatchString(v)
	case c.fn == fnStartsWith:
		hit = strings.HasPrefix(v, c.values[0])
	case c.fn == fnEndsWith:
		hit = strings.HasSuffix(v, c.values[0])
	case c.fn == fnHasSubstring || c.op == opHas:
		hit = strings.Contains(v, c.values[0])
	default:
		hit = slices.Contains(c.values, v)
	}

	return hit != (c.op == opNe)
}

func unsupportedFilterField(key string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Field filter had an invalid value: unsupported field %q.", key)
}

func badFilter(raw string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Field filter had an invalid value of %q: could not parse the filter.", raw)
}

// parseFilter parses the AND-joined subset of the monitoring filter language.
func parseFilter(raw string) ([]clause, error) {
	toks, ok := lexFilter(raw)
	if !ok {
		return nil, badFilter(raw)
	}

	var out []clause

	for i := 0; i < len(toks); {
		if strings.EqualFold(toks[i].text, "AND") && !toks[i].quoted && len(out) > 0 {
			i++
		}

		c, next, ok := parseClause(toks, i)
		if !ok {
			return nil, badFilter(raw)
		}

		out = append(out, c)
		i = next
	}

	return out, nil
}

type token struct {
	text   string
	quoted bool
}

// is reports whether the token is the given punctuation.
func (t token) is(s string) bool {
	return !t.quoted && t.text == s
}

func parseClause(toks []token, i int) (c clause, next int, ok bool) {
	const minTerm = 3

	if i+minTerm > len(toks) {
		return c, 0, false
	}

	c.key, c.op = canonicalKey(toks[i].text), toks[i+1].text
	if c.op != opEq && c.op != opNe && c.op != opHas {
		return c, 0, false
	}

	v := toks[i+2]
	i += minTerm

	if v.quoted || i >= len(toks) || !toks[i].is("(") {
		c.values = []string{v.text}

		return c, i, true
	}

	c.fn = v.text

	c.values, next, ok = parseArgs(toks, i+1)
	if !ok || c.op == opHas {
		return c, 0, false
	}

	c.re, ok = compileCall(c.fn, c.values)

	return c, next, ok
}

// compileCall checks a value function and its arguments, and compiles the
// pattern of a regex match.
func compileCall(fn string, args []string) (*regexp.Regexp, bool) {
	switch fn {
	case fnOneOf:
		return nil, len(args) <= maxOneOf
	case fnStartsWith, fnEndsWith, fnHasSubstring:
		return nil, len(args) == 1
	case fnRegex:
		if len(args) != 1 {
			return nil, false
		}

		re, err := regexp.Compile("^(?:" + args[0] + ")$")

		return re, err == nil
	default:
		return nil, false
	}
}

// parseArgs reads a value function's arguments up to the closing parenthesis.
func parseArgs(toks []token, i int) (values []string, next int, ok bool) {
	for ; i < len(toks); i++ {
		if toks[i].is(")") {
			return values, i + 1, len(values) > 0
		}

		if !toks[i].is(",") {
			values = append(values, toks[i].text)
		}
	}

	return nil, 0, false
}

// canonicalKey folds the "label" and "labels" spellings together.
func canonicalKey(k string) string {
	for _, p := range []string{keyMetricLabels, keyResourceLabels} {
		if rest, ok := strings.CutPrefix(k, strings.TrimSuffix(p, "s.")+"."); ok {
			return p + rest
		}
	}

	return k
}

func lexFilter(s string) ([]token, bool) {
	var toks []token

	for i := 0; i < len(s); {
		if strings.IndexByte(" \t\n", s[i]) >= 0 {
			i++

			continue
		}

		t, n := lexToken(s[i:])
		if n == 0 {
			return nil, false
		}

		toks = append(toks, t)
		i += n
	}

	return toks, true
}

// lexToken reads the token at the start of s. A zero length is a lex error.
func lexToken(s string) (t token, n int) {
	switch {
	case s[0] == '\'':
		// The filter language does not allow apostrophes to quote strings.
		return token{}, 0
	case s[0] == '"':
		v, size, ok := lexString(s)
		if !ok {
			return token{}, 0
		}

		return token{text: v, quoted: true}, size
	case strings.HasPrefix(s, opNe):
		return token{text: opNe}, len(opNe)
	case strings.IndexByte("=:(),", s[0]) >= 0:
		return token{text: s[:1]}, 1
	default:
		n = strings.IndexAny(s, " \t\n\"'=:!(),")
		if n < 0 {
			n = len(s)
		}

		return token{text: s[:n]}, n
	}
}

// lexString reads a quoted string at the start of s and returns its value and
// the bytes consumed. A backslash escapes the quote or itself and is otherwise
// kept, as regex patterns need it.
func lexString(s string) (val string, n int, ok bool) {
	quote := s[0]

	var b strings.Builder

	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s) && (s[i+1] == quote || s[i+1] == '\\'):
			i++
			b.WriteByte(s[i])
		case s[i] == quote:
			return b.String(), i + 1, true
		default:
			b.WriteByte(s[i])
		}
	}

	return "", 0, false
}

// matchDoc applies list-filter clauses to a resource document.
func matchDoc(doc map[string]any, clauses []clause) (bool, error) {
	for _, c := range clauses {
		var v string

		key := camelCase(c.key)

		if label, ok := strings.CutPrefix(c.key, "user_labels."); ok {
			v = strMap(doc, fieldUserLabels)[label]
		} else if key == fieldName || key == fieldDisplayName || key == fieldType {
			v = str(doc, key)
		} else {
			return false, unsupportedFilterField(c.key)
		}

		if !c.matches(v) {
			return false, nil
		}
	}

	return true, nil
}
