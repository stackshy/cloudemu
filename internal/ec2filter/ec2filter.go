// Package ec2filter matches the values of an EC2 Describe filter. As on AWS, a
// value may hold wildcards: * stands for any number of characters, ? for zero
// or one, and a backslash makes the next character literal.
package ec2filter

// Match reports whether one of values matches the attribute field. An empty
// field means the resource has no such attribute, so no wildcard matches it.
func Match(values []string, field string) bool {
	for _, v := range values {
		if v == field || (field != "" && matches(v, field)) {
			return true
		}
	}

	return false
}

// MatchTag reports whether one of values matches the value or key of a tag the
// resource has. Unlike an attribute, a tag value may be empty and still match *.
func MatchTag(values []string, tag string) bool {
	for _, v := range values {
		if matches(v, tag) {
			return true
		}
	}

	return false
}

// token is one character of a pattern, or a wildcard.
type token struct {
	r    rune
	wild bool
}

func parse(pattern string) []token {
	var (
		out     []token
		escaped bool
	)

	for _, r := range pattern {
		if r == '\\' && !escaped {
			escaped = true
			continue
		}

		out = append(out, token{r: r, wild: !escaped && (r == '*' || r == '?')})
		escaped = false
	}

	if escaped {
		out = append(out, token{r: '\\'})
	}

	return out
}

// matches walks s once and keeps every pattern position that can still match,
// so a pattern with many wildcards stays cheap.
func matches(pattern, s string) bool {
	tokens := parse(pattern)

	at := make([]bool, len(tokens)+1)
	at[0] = true
	skipWildcards(tokens, at)

	for _, r := range s {
		next := make([]bool, len(tokens)+1)

		for i, t := range tokens {
			switch {
			case !at[i]:
			case t.wild && t.r == '*':
				next[i] = true
			case t.wild || t.r == r:
				next[i+1] = true
			}
		}

		skipWildcards(tokens, next)
		at = next
	}

	return at[len(tokens)]
}

// skipWildcards adds the positions reached by letting a wildcard match nothing.
func skipWildcards(tokens []token, at []bool) {
	for i, t := range tokens {
		if at[i] && t.wild {
			at[i+1] = true
		}
	}
}
