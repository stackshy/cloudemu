package ocm

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

// The OCM list call takes a `search` expression in a small SQL-like language.
// `rosa` resolves every cluster key with
//
//	product.id = 'rosa' AND (id = 'K' OR name = 'K' OR external_id = 'K')
//
// and, once it knows the AWS creator, adds
//
//	AND (properties.rosa_creator_arn LIKE 'arn:%:<account>:%' OR aws.sts.role_arn LIKE 'arn:%:<account>:%')
//
// It switches on the returned total, so the handler has to evaluate the
// expression instead of returning every cluster. Supported: the =, !=, LIKE and
// ILIKE operators (LIKE patterns are anchored; % matches any run, _ one
// character; ILIKE ignores case), AND / OR (AND binds tighter), parentheses, and
// single-quoted strings ('' is a literal quote). Fields: id, name, external_id,
// state, product.id, cloud_provider.id, region.id, version.id,
// aws.sts.role_arn, aws.sts.support_role_arn and properties.<key>. Anything else
// is an error, which the handler answers with 400 rather than guessing.

var errSearchSyntax = errors.New("ocm: unsupported search expression")

// searchFilter reports whether a cluster matches a parsed search.
type searchFilter func(c *ocmdriver.Cluster) bool

// parseSearch compiles a search expression. An empty expression matches all.
func parseSearch(expr string) (searchFilter, error) {
	if strings.TrimSpace(expr) == "" {
		return func(*ocmdriver.Cluster) bool { return true }, nil
	}

	toks, err := tokenizeSearch(expr)
	if err != nil {
		return nil, err
	}

	p := &searchParser{toks: toks}

	f, err := p.parseOr()
	if err != nil {
		return nil, err
	}

	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("%w: unexpected %q", errSearchSyntax, p.toks[p.pos].text)
	}

	return f, nil
}

type searchToken struct {
	kind byte // 'i' identifier/keyword, 's' string, 'o' operator, '(' or ')'
	text string
}

func tokenizeSearch(s string) ([]searchToken, error) {
	var toks []searchToken

	for i := 0; i < len(s); {
		if isSearchSpace(s[i]) {
			i++

			continue
		}

		tok, next, err := nextSearchToken(s, i)
		if err != nil {
			return nil, err
		}

		toks = append(toks, tok)
		i = next
	}

	return toks, nil
}

func isSearchSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n'
}

func isSearchIdentByte(c byte) bool {
	return c == '_' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// nextSearchToken reads the token that starts at s[i] and returns it with the
// index of the byte after it.
func nextSearchToken(s string, i int) (tok searchToken, next int, err error) {
	c := s[i]

	switch {
	case c == '(' || c == ')':
		return searchToken{kind: c, text: string(c)}, i + 1, nil
	case c == '=':
		return searchToken{kind: 'o', text: "="}, i + 1, nil
	case strings.HasPrefix(s[i:], "!="):
		return searchToken{kind: 'o', text: "!="}, i + len("!="), nil
	case c == '\'':
		lit, end, lerr := readSearchString(s, i)

		return searchToken{kind: 's', text: lit}, end, lerr
	case isSearchIdentByte(c):
		j := i
		for j < len(s) && isSearchIdentByte(s[j]) {
			j++
		}

		return searchToken{kind: 'i', text: s[i:j]}, j, nil
	}

	return searchToken{}, 0, fmt.Errorf("%w: unexpected character %q", errSearchSyntax, c)
}

// readSearchString reads a single-quoted literal starting at s[start] and
// returns its value and the index after the closing quote.
func readSearchString(s string, start int) (value string, next int, err error) {
	var b strings.Builder

	for i := start + 1; i < len(s); i++ {
		if s[i] != '\'' {
			b.WriteByte(s[i])

			continue
		}

		if i+1 < len(s) && s[i+1] == '\'' {
			b.WriteByte('\'')

			i++

			continue
		}

		return b.String(), i + 1, nil
	}

	return "", 0, fmt.Errorf("%w: unterminated string", errSearchSyntax)
}

// comparisonTokens is the length of one comparison: field, operator, value.
const comparisonTokens = 3

type searchParser struct {
	toks []searchToken
	pos  int
}

func (p *searchParser) peek() *searchToken {
	if p.pos < len(p.toks) {
		return &p.toks[p.pos]
	}

	return nil
}

func (p *searchParser) peekKeyword(kw string) bool {
	t := p.peek()

	return t != nil && t.kind == 'i' && strings.EqualFold(t.text, kw)
}

func (p *searchParser) parseOr() (searchFilter, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}

	for p.peekKeyword("or") {
		p.pos++

		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}

		l, r := left, right
		left = func(c *ocmdriver.Cluster) bool { return l(c) || r(c) }
	}

	return left, nil
}

func (p *searchParser) parseAnd() (searchFilter, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}

	for p.peekKeyword("and") {
		p.pos++

		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}

		l, r := left, right
		left = func(c *ocmdriver.Cluster) bool { return l(c) && r(c) }
	}

	return left, nil
}

func (p *searchParser) parsePrimary() (searchFilter, error) {
	t := p.peek()
	if t == nil {
		return nil, fmt.Errorf("%w: unexpected end", errSearchSyntax)
	}

	if t.kind == '(' {
		p.pos++

		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}

		if c := p.peek(); c == nil || c.kind != ')' {
			return nil, fmt.Errorf("%w: missing )", errSearchSyntax)
		}

		p.pos++

		return inner, nil
	}

	return p.parseComparison()
}

func (p *searchParser) parseComparison() (searchFilter, error) {
	if len(p.toks)-p.pos < comparisonTokens {
		return nil, fmt.Errorf("%w: incomplete comparison", errSearchSyntax)
	}

	field, op, val := p.toks[p.pos], p.toks[p.pos+1], p.toks[p.pos+2]
	if field.kind != 'i' || !isSearchOperator(op) || val.kind != 's' {
		return nil, fmt.Errorf("%w: want <field> = '<value>' near %q", errSearchSyntax, field.text)
	}

	get, ok := searchField(field.text)
	if !ok {
		return nil, fmt.Errorf("%w: unknown field %q", errSearchSyntax, field.text)
	}

	p.pos += 3

	if op.kind == 'o' {
		want, negate := val.text, op.text == "!="

		return func(c *ocmdriver.Cluster) bool { return (get(c) == want) != negate }, nil
	}

	like := likeRegexp(val.text, strings.EqualFold(op.text, "ilike"))

	return func(c *ocmdriver.Cluster) bool { return like.MatchString(get(c)) }, nil
}

// isSearchOperator reports whether t is =, != or the LIKE / ILIKE keyword.
func isSearchOperator(t searchToken) bool {
	return t.kind == 'o' || (t.kind == 'i' && (strings.EqualFold(t.text, "like") || strings.EqualFold(t.text, "ilike")))
}

// likeRegexp compiles a SQL LIKE pattern into an anchored regexp: % matches any
// run of characters, _ exactly one, everything else itself.
func likeRegexp(pattern string, ignoreCase bool) *regexp.Regexp {
	var b strings.Builder

	if ignoreCase {
		b.WriteString("(?i)")
	}

	b.WriteString("^")

	for _, r := range pattern {
		switch r {
		case '%':
			b.WriteString("(?s:.*)")
		case '_':
			b.WriteString("(?s:.)")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}

	b.WriteString("$")

	return regexp.MustCompile(b.String())
}

// searchField returns the cluster value a search field compares. external_id is
// empty because the emulator mints no external ids, so it never matches a
// non-empty key.
func searchField(name string) (func(*ocmdriver.Cluster) string, bool) {
	// Property keys are case-sensitive, like the map they index.
	if key, ok := strings.CutPrefix(name, "properties."); ok && key != "" {
		return func(c *ocmdriver.Cluster) string { return c.Properties[key] }, true
	}

	get, ok := searchFields[strings.ToLower(name)]

	return get, ok
}

// searchFields maps each fixed search field (lowercase) to the cluster value it
// compares.
//
//nolint:gochecknoglobals // fixed lookup table.
var searchFields = map[string]func(*ocmdriver.Cluster) string{
	"id":                       func(c *ocmdriver.Cluster) string { return c.ID },
	"name":                     func(c *ocmdriver.Cluster) string { return c.Name },
	"external_id":              func(*ocmdriver.Cluster) string { return "" },
	"state":                    func(c *ocmdriver.Cluster) string { return c.State },
	"product.id":               func(c *ocmdriver.Cluster) string { return c.Product },
	"cloud_provider.id":        func(c *ocmdriver.Cluster) string { return c.CloudProvider },
	"region.id":                func(c *ocmdriver.Cluster) string { return c.Region },
	"version.id":               func(c *ocmdriver.Cluster) string { return "openshift-v" + c.Version },
	"aws.sts.role_arn":         func(c *ocmdriver.Cluster) string { return c.STSRoleARN },
	"aws.sts.support_role_arn": func(c *ocmdriver.Cluster) string { return c.STSSupportRoleARN },
}
