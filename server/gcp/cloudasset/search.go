package cloudasset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// matcher reports whether a search result satisfies a query.
type matcher func(result map[string]any) bool

const (
	opAnd = "AND"
	opOr  = "OR"

	keyAssetType = "assetType"
	keyLocation  = "location"
	keyService   = "service"
)

var errSearchSyntax = errors.New("invalid query")

// searchParser parses a searchAllResources query: terms and field:value or
// field=value restrictions combined with AND, OR, NOT and parentheses. OR binds
// tighter than AND, and adjacent terms are joined by AND.
type searchParser struct {
	tokens []string
	pos    int
	// leaf builds the matcher of one restriction.
	leaf func(token string) (matcher, error)
}

// searchTokens splits a query on spaces and parentheses, keeping quoted text
// in its token.
func searchTokens(query string) ([]string, error) {
	var (
		out    []string
		cur    strings.Builder
		quoted bool
	)

	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}

	for _, c := range query {
		switch {
		case c == '"':
			quoted = !quoted

			cur.WriteRune(c)
		case quoted:
			cur.WriteRune(c)
		case strings.ContainsRune("() \t\n", c):
			flush()

			if c == '(' || c == ')' {
				out = append(out, string(c))
			}
		default:
			cur.WriteRune(c)
		}
	}

	flush()

	if quoted {
		return nil, fmt.Errorf("%w: unterminated quote", errSearchSyntax)
	}

	return out, nil
}

func (p *searchParser) peek() string {
	if p.pos < len(p.tokens) {
		return p.tokens[p.pos]
	}

	return ""
}

func (p *searchParser) take() string {
	t := p.peek()
	p.pos++

	return t
}

// all parses the AND level. prefix is the field a parenthesized group applies
// to, as in name:(a OR b).
func (p *searchParser) all(prefix string) (matcher, error) {
	var parts []matcher

	for {
		m, err := p.any(prefix)
		if err != nil {
			return nil, err
		}

		parts = append(parts, m)

		if p.peek() == opAnd {
			p.take()
		} else if t := p.peek(); t == "" || t == ")" {
			break
		}
	}

	return func(res map[string]any) bool {
		for _, m := range parts {
			if !m(res) {
				return false
			}
		}

		return true
	}, nil
}

// any parses the OR level.
func (p *searchParser) any(prefix string) (matcher, error) {
	var parts []matcher

	for {
		m, err := p.unary(prefix)
		if err != nil {
			return nil, err
		}

		parts = append(parts, m)

		if p.peek() != opOr {
			break
		}

		p.take()
	}

	return func(res map[string]any) bool {
		for _, m := range parts {
			if m(res) {
				return true
			}
		}

		return false
	}, nil
}

// isDelimiter reports a token that cannot start a term.
func isDelimiter(t string) bool {
	return t == "" || t == ")" || t == opAnd || t == opOr
}

func (p *searchParser) unary(prefix string) (matcher, error) {
	switch t := p.take(); {
	case isDelimiter(t):
		return nil, fmt.Errorf("%w: unexpected %q", errSearchSyntax, t)
	case t == "NOT":
		m, err := p.unary(prefix)
		if err != nil {
			return nil, err
		}

		return func(res map[string]any) bool { return !m(res) }, nil
	case t == "(":
		return p.group(prefix)
	case (strings.HasSuffix(t, ":") || strings.HasSuffix(t, "=")) && p.peek() == "(":
		p.take()

		return p.group(t)
	default:
		return p.leaf(prefix + t)
	}
}

func (p *searchParser) group(prefix string) (matcher, error) {
	m, err := p.all(prefix)
	if err != nil {
		return nil, err
	}

	if p.take() != ")" {
		return nil, fmt.Errorf("%w: missing \")\"", errSearchSyntax)
	}

	return m, nil
}

// searchMatcher compiles query. A nil matcher accepts every result.
func (h *Handler) searchMatcher(ctx context.Context, query, scope string, assetTypes []string) (matcher, error) {
	tokens, err := searchTokens(query)
	if err != nil || len(tokens) == 0 {
		return nil, err
	}

	p := &searchParser{tokens: tokens, leaf: func(token string) (matcher, error) {
		if engineToken(token) {
			return h.engineMatcher(ctx, token, scope, assetTypes)
		}

		return textMatcher(token), nil
	}}

	m, err := p.all("")
	if err == nil && p.pos < len(p.tokens) {
		err = fmt.Errorf("%w: unexpected %q", errSearchSyntax, p.peek())
	}

	return m, err
}

// engineToken reports whether a restriction is one the resource engine
// resolves itself, because it maps GCP names to portable ones.
func engineToken(token string) bool {
	key, val, ok := strings.Cut(token, ":")
	if !ok || val == "" || val == "*" {
		return false
	}

	return key == keyService || key == keyAssetType || key == keyLocation ||
		strings.HasPrefix(key, "labels.") || strings.HasPrefix(key, "tags.")
}

func (h *Handler) engineMatcher(ctx context.Context, token, scope string, assetTypes []string) (matcher, error) {
	names := map[any]bool{}
	parsed := parseFilter(token)

	if !parsed.ForceEmpty {
		results, err := userLabels(h.engine.List(ctx, parsed.Query))
		if err != nil {
			return nil, err
		}

		for _, res := range h.formatSearchResults(results, scope, assetTypes) {
			names[res["name"]] = true
		}
	}

	return func(res map[string]any) bool { return names[res["name"]] }, nil
}

// textMatcher matches a bare term against the whole result, or a field
// restriction against that field: "=" is exact and ":" a case blind part.
// Comparisons on timestamps are not modeled and match everything.
func textMatcher(token string) matcher {
	if strings.ContainsAny(token, "<>") {
		return func(map[string]any) bool { return true }
	}

	i := strings.IndexAny(token, ":=")
	if i < 0 {
		term := unquoteTerm(token)

		return func(res map[string]any) bool {
			b, err := json.Marshal(res)

			return err == nil && strings.Contains(strings.ToLower(string(b)), term)
		}
	}

	field, value, exact := token[:i], token[i+1:], token[i] == '='

	return func(res map[string]any) bool {
		got, found := resultField(res, field)

		switch {
		case !found:
			return false
		case exact:
			return got == strings.Trim(value, `"`)
		default:
			return strings.Contains(strings.ToLower(got), unquoteTerm(value))
		}
	}
}

func unquoteTerm(s string) string {
	return strings.ToLower(strings.Trim(s, `"*`))
}

// resultField reads a top level field or labels.{key} of a result.
func resultField(res map[string]any, field string) (string, bool) {
	if key, ok := strings.CutPrefix(field, "labels."); ok {
		labels, _ := res["labels"].(map[string]string)
		v, found := labels[key]

		return v, found
	}

	v, ok := res[field].(string)

	return v, ok
}

// filterResults keeps the results match accepts.
func filterResults(results []map[string]any, match matcher) []map[string]any {
	if match == nil {
		return results
	}

	out := make([]map[string]any, 0, len(results))

	for _, res := range results {
		if match(res) {
			out = append(out, res)
		}
	}

	return out
}
