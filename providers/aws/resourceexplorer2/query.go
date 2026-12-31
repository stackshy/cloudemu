package resourceexplorer2

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The search query language. A query is a list of terms separated by spaces:
//
//	service:ec2,s3     filter; comma-separated values are alternatives
//	bucket             free-form keyword, matched as a whole word
//	"a phrase"         quoted text, kept together
//	term*              prefix match, at the end of a term only
//	-term              negation of a filter or keyword
//	\*                 escaped special character
//
// Filters are joined with AND, keywords with OR. Matching ignores case. A term
// that looks like a filter but has an unknown name is a keyword. So is a filter
// other than a tag filter that has no usable value, when Search runs through a
// view that includes tags; everywhere else it is an error.
//
// tag.<key>:<value> is a CloudEmu extension that AWS does not have; the AWS
// form is tag:<key>=<value>.

const (
	filterTag       = "tag"
	filterTagKey    = "tag.key"
	filterTagValue  = "tag.value"
	filterApp       = "application"
	filterSupports  = "resourcetype.supports"
	tagExtPrefix    = "tag."
	awsTagPrefix    = "aws:"
	applicationTag  = "awsapplication"
	applicationPath = ":group/"
)

// document is an indexed resource in the lower-cased form queries match on.
type document struct {
	account, arn, region, service, resourceType string
	taggable                                    bool
	tags                                        map[string]string
	text                                        []string // everything keywords can match
}

// matcher reports whether a document satisfies one filter value.
type matcher func(*document) bool

// filter is one filter term: any of its values may match.
type filter struct {
	negate bool
	any    []matcher
}

func (f *filter) matches(d *document) bool {
	return f.negate != slices.ContainsFunc(f.any, func(m matcher) bool { return m(d) })
}

// keyword is one free-form term.
type keyword struct {
	negate bool
	pattern
}

// query is a parsed query string.
type query struct {
	filters  []filter
	keywords []keyword
	// usesTags is set when a filter needs the view to include tags.
	usesTags bool
	// hasTagFilter is set by the filters AWS calls tag filters.
	hasTagFilter bool
	// malformed is the error of the first filter without a usable value. Such a
	// filter is also in keywords, for the searches that read it as free text.
	malformed error
}

// match reports whether d satisfies q, and how many keywords it matched.
func (q *query) match(d *document) (score int, ok bool) {
	for i := range q.filters {
		if !q.filters[i].matches(d) {
			return 0, false
		}
	}

	wanted := false

	for i := range q.keywords {
		k := &q.keywords[i]
		hit := slices.ContainsFunc(d.text, k.inText)

		switch {
		case k.negate && hit:
			return 0, false
		case k.negate:
		default:
			wanted = true

			if hit {
				score++
			}
		}
	}

	return score, !wanted || score > 0
}

// pattern is a value to compare with: exact, or a prefix when it ended in *.
type pattern struct {
	text   string
	prefix bool
}

func (p pattern) matches(s string) bool {
	if p.prefix {
		return strings.HasPrefix(s, p.text)
	}

	return s == p.text
}

// inText reports whether p occurs in s on word boundaries.
func (p pattern) inText(s string) bool {
	if p.text == "" {
		return p.prefix
	}

	for from := 0; ; {
		i := strings.Index(s[from:], p.text)
		if i < 0 {
			return false
		}

		start, end := from+i, from+i+len(p.text)
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		after, _ := utf8.DecodeRuneInString(s[end:])

		if !isWord(before) && (p.prefix || !isWord(after)) {
			return true
		}

		_, size := utf8.DecodeRuneInString(s[start:])
		from = start + size
	}
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// char is a query character. Quoted and escaped characters lose their special
// meaning, except that a quoted = still separates a tag's key and value.
type char struct {
	r               rune
	quoted, escaped bool
}

func (c char) is(r rune) bool { return c.r == r && !c.quoted && !c.escaped }

type term []char

func (t term) String() string {
	var b strings.Builder
	for _, c := range t {
		b.WriteRune(c.r)
	}

	return strings.ToLower(b.String())
}

// split cuts t at every unquoted sep.
func (t term) split(sep rune) []term {
	var out []term

	for {
		i := slices.IndexFunc(t, func(c char) bool { return c.is(sep) })
		if i < 0 {
			return append(out, t)
		}

		out = append(out, t[:i])
		t = t[i+1:]
	}
}

func (t term) pattern() pattern {
	if n := len(t); n > 0 && t[n-1].is('*') {
		return pattern{text: t[:n-1].String(), prefix: true}
	}

	return pattern{text: t.String()}
}

// lex splits a query string into terms.
func lex(s string) []term {
	var (
		out             []term
		quoted, escaped bool
	)

	cur := make(term, 0, len(s))

	for _, r := range s {
		switch {
		case escaped:
			cur = append(cur, char{r: r, quoted: quoted, escaped: true})
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case unicode.IsSpace(r) && !quoted:
			// The next term grows past this one in the same array.
			out = append(out, cur)
			cur = cur[len(cur):]
		default:
			cur = append(cur, char{r: r, quoted: quoted})
		}
	}

	return slices.DeleteFunc(append(out, cur), func(t term) bool { return len(t) == 0 })
}

// parseQuery parses a query string.
func parseQuery(s string) (*query, error) {
	q := &query{}

	for _, t := range lex(s) {
		negate := t[0].is('-')
		if negate {
			t = t[1:]
		}

		isFilter, err := q.addFilter(t, negate)
		if err != nil {
			return nil, err
		}

		if !isFilter {
			q.addKeywords(t, negate)
		}
	}

	return q, nil
}

// parseFilterString parses the filter of a view or of ListResources, which
// cannot hold free-form text.
func parseFilterString(s string) (*query, error) {
	if utf8.RuneCountInString(s) > maxFilterLen {
		return nil, invalid("FilterString must be at most %d characters", maxFilterLen)
	}

	q, err := parseQuery(s)
	if err != nil {
		return nil, err
	}

	if q.malformed != nil {
		return nil, q.malformed
	}

	if len(q.keywords) > 0 {
		return nil, invalid("FilterString supports only filters, not free-form text: %q", q.keywords[0].text)
	}

	return q, nil
}

// addKeywords adds t's hyphen-separated parts as keywords.
func (q *query) addKeywords(t term, negate bool) {
	for _, part := range t.split('-') {
		if len(part) > 0 {
			q.keywords = append(q.keywords, keyword{negate: negate, pattern: part.pattern()})
		}
	}
}

// addFilter adds t to q when it is a filter. Only a malformed tag filter is an
// error at once: AWS may read any other one as free text.
func (q *query) addFilter(t term, negate bool) (isFilter bool, err error) {
	colon := slices.IndexFunc(t, func(c char) bool { return c.is(':') })
	if colon < 0 {
		return false, nil
	}

	name, value := t[:colon].String(), t[colon+1:]

	build := filterBuilder(name)
	if build == nil {
		return false, nil
	}

	f := filter{negate: negate}

	for _, v := range value.split(',') {
		m, err := build(name, v)
		if err != nil && isTagFilter(name) {
			return true, err
		}

		if err != nil {
			q.malformed = cmp.Or(q.malformed, err)

			return false, nil
		}

		f.any = append(f.any, m)
	}

	q.filters = append(q.filters, f)
	q.noteTags(name)

	return true, nil
}

// noteTags records what the filter called name means for the tags of the view.
func (q *query) noteTags(name string) {
	q.hasTagFilter = q.hasTagFilter || isTagFilter(name)

	// tagExtPrefix covers tag.key, tag.value and the tag.<key> extension.
	if name == filterTag || name == filterApp || strings.HasPrefix(name, tagExtPrefix) {
		q.usesTags = true
	}
}

// isTagFilter reports whether name is one of the filters AWS calls tag filters.
func isTagFilter(name string) bool {
	return name == filterTag || name == filterTagKey || name == filterTagValue
}

type buildFunc func(name string, value term) (matcher, error)

// filterBuilders holds the constructor of every named filter.
//
//nolint:gochecknoglobals // immutable lookup table.
var filterBuilders = map[string]buildFunc{
	"accountid":    fieldFilter(func(d *document) string { return d.account }),
	"id":           fieldFilter(func(d *document) string { return d.arn }),
	"region":       fieldFilter(func(d *document) string { return d.region }),
	"resourcetype": fieldFilter(func(d *document) string { return d.resourceType }),
	"service":      fieldFilter(func(d *document) string { return d.service }),
	filterSupports: supportsFilter,
	filterTag:      tagFilter,
	filterTagKey:   tagAnyFilter(func(p pattern, k, _ string) bool { return p.matches(k) }),
	filterTagValue: tagAnyFilter(func(p pattern, _, v string) bool { return p.matches(v) }),
	filterApp:      tagAnyFilter(matchApplication),
}

// filterBuilder returns the constructor of the named filter, or nil when there
// is no such filter.
func filterBuilder(name string) buildFunc {
	if build, ok := filterBuilders[name]; ok {
		return build
	}

	if len(name) > len(tagExtPrefix) && strings.HasPrefix(name, tagExtPrefix) {
		return tagExtensionFilter
	}

	return nil
}

func needValue(name string, v term) error {
	if len(v) == 0 {
		return invalid("filter %s: has an empty value", name)
	}

	return nil
}

func fieldFilter(field func(*document) string) buildFunc {
	return func(name string, v term) (matcher, error) {
		p := v.pattern()

		return func(d *document) bool { return p.matches(field(d)) }, needValue(name, v)
	}
}

func supportsFilter(name string, v term) (matcher, error) {
	if v.String() != filterTag+"s" {
		return nil, invalid("filter %s: supports only the value tags", name)
	}

	return func(d *document) bool { return d.taggable }, nil
}

// tagAnyFilter matches when any single tag satisfies match.
func tagAnyFilter(match func(p pattern, key, value string) bool) buildFunc {
	return func(name string, v term) (matcher, error) {
		p := v.pattern()

		return func(d *document) bool {
			for k, val := range d.tags {
				if match(p, k, val) {
					return true
				}
			}

			return false
		}, needValue(name, v)
	}
}

// matchApplication compares p with the awsApplication tag, whose value is a
// resource group ARN (...:group/<name>/<id>), by ARN or by name.
func matchApplication(p pattern, key, value string) bool {
	if key != applicationTag {
		return false
	}

	_, rest, _ := strings.Cut(value, applicationPath)
	name, _, _ := strings.Cut(rest, "/")

	return p.matches(value) || (name != "" && p.matches(name))
}

func tagFilter(name string, v term) (matcher, error) {
	switch v.String() {
	case "all":
		return func(d *document) bool { return len(d.tags) > 0 }, nil
	case "none":
		return func(d *document) bool { return !hasUserTag(d.tags) }, nil
	}

	eq := slices.IndexFunc(v, func(c char) bool { return c.is('=') })
	if eq < 0 {
		eq = slices.IndexFunc(v, func(c char) bool { return c.r == '=' && !c.escaped })
	}

	if eq < 1 {
		return nil, invalid("filter %s: needs <key>=<value>, all or none", name)
	}

	key, value := v[:eq].String(), v[eq+1:].pattern()

	return func(d *document) bool {
		got, ok := d.tags[key]

		return ok && value.matches(got)
	}, nil
}

func hasUserTag(tags map[string]string) bool {
	for k := range tags {
		if !strings.HasPrefix(k, awsTagPrefix) {
			return true
		}
	}

	return false
}

// tagExtensionFilter is CloudEmu's tag.<key>:<value>; no value matches any.
func tagExtensionFilter(name string, v term) (matcher, error) {
	key, value := strings.TrimPrefix(name, tagExtPrefix), v.pattern()

	return func(d *document) bool {
		got, ok := d.tags[key]

		return ok && (len(v) == 0 || value.matches(got))
	}, nil
}
