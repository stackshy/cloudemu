package metricmath

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Searcher lists the metrics SEARCH() can find, which are the ones that
// reported data in the past two weeks.
type Searcher func() ([]driver.MetricIdentifier, error)

// maxSearchLen is the longest search expression CloudWatch accepts.
const maxSearchLen = 1024

// maxSearchSeries is the most time series one SEARCH returns. CloudWatch
// says a graph displays as many as 500 time series. The ones past that are
// left out and the call still succeeds.
const maxSearchSeries = 500

// defaultSearchPeriod is the period of SEARCH() results when neither the
// call nor the request gives one.
const defaultSearchPeriod = 300

// defaultSearchStat is the statistic of SEARCH() results when the call has none.
const defaultSearchStat = "Average"

func searchFunc() funcSpec {
	return funcSpec{
		minArgs: 1, maxArgs: 3,
		sig: func(_ *typer, args []node, ts []vtype) (vtype, error) {
			for i, t := range ts {
				want := tString
				if i == searchArgsWithPer-1 {
					want = tScalar
				}

				if t != want {
					return 0, typeError("SEARCH", want.String(), t)
				}
			}

			lit, ok := args[0].(stringNode)
			if !ok {
				return 0, fmt.Errorf("%w: the SEARCH expression must be a quoted string", errMathParse)
			}

			if _, err := parseSearch(lit.val); err != nil {
				return 0, err
			}

			return tArray, nil
		},
		eval: evalSearch,
	}
}

func evalSearch(s scope, args []node) (result, error) {
	strs := make([]string, 0, len(args))

	for _, a := range args[:min(len(args), searchMaxStrArgs)] {
		r, err := a.evaluate(s)
		if err != nil {
			return result{}, err
		}

		strs = append(strs, r.str)
	}

	period, err := searchPeriod(s, args)
	if err != nil {
		return result{}, err
	}

	stat := defaultSearchStat
	if len(strs) > 1 {
		stat = strs[1]
	}

	q, err := parseSearch(strs[0])
	if err != nil {
		return result{}, err
	}

	if s.e.searcher == nil {
		return arrayResult(nil), nil
	}

	ids, err := s.e.searcher()
	if err != nil {
		return result{}, err
	}

	return s.e.searchResults(q, ids, stat, period)
}

// searchPeriod is the period of SEARCH results: the third argument, else the
// period asked for, else the period of the entry, else 300.
func searchPeriod(s scope, args []node) (int, error) {
	period := s.period

	if len(args) == searchArgsWithPer {
		p, err := scalarArg(s, args[searchArgsWithPer-1])
		if err != nil {
			return 0, err
		}

		period = int(p)
	}

	if period <= 0 {
		period = s.hint
	}

	if period <= 0 {
		period = defaultSearchPeriod
	}

	return period, nil
}

func (e *Evaluator) searchResults(q *searchQuery, ids []driver.MetricIdentifier, stat string, period int) (result, error) {
	var matched []driver.MetricIdentifier

	for _, id := range ids {
		if q.matches(id) {
			matched = append(matched, id)
		}
	}

	sort.SliceStable(matched, func(i, j int) bool { return identityKey(matched[i]) < identityKey(matched[j]) })

	matched = matched[:min(len(matched), maxSearchSeries)]
	items := make([]LabeledSeries, 0, len(matched))

	for _, id := range matched {
		ser, err := e.fetch(&driver.MetricStat{
			Namespace: id.Namespace, MetricName: id.MetricName, Dimensions: id.Dimensions, Period: period, Stat: stat,
		}, period)
		if err != nil {
			return result{}, err
		}

		items = append(items, LabeledSeries{Series: ser, Label: searchLabel(id)})
	}

	r := arrayResult(items)
	r.period = period

	return r, nil
}

// SearchPeriods returns the period arguments of the SEARCH calls in expr that
// are written as numbers. GetMetricData checks them as metric periods, so a
// bad one fails whether or not the search finds a metric.
func SearchPeriods(expr string) []float64 {
	n, err := parseExpression(expr)
	if err != nil {
		return nil
	}

	var out []float64

	walk(n, func(n node) {
		c, ok := n.(callNode)
		if !ok || c.name != fnSearch || len(c.args) != searchArgsWithPer {
			return
		}

		if num, ok := c.args[searchArgsWithPer-1].(numberNode); ok {
			out = append(out, num.val)
		}
	})

	return out
}

func identityKey(id driver.MetricIdentifier) string {
	return id.Namespace + "\x00" + id.MetricName + "\x00" + dimensionText(id.Dimensions)
}

func dimensionText(d map[string]string) string {
	names := make([]string, 0, len(d))
	for n := range d {
		names = append(names, n)
	}

	sort.Strings(names)

	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, n+"="+d[n])
	}

	return strings.Join(parts, ",")
}

// searchLabel is the metric name followed by the dimension values. AWS does
// not document the label of a SEARCH result.
func searchLabel(id driver.MetricIdentifier) string {
	names := make([]string, 0, len(id.Dimensions))
	for n := range id.Dimensions {
		names = append(names, n)
	}

	sort.Strings(names)

	parts := make([]string, 1, 1+len(names))
	parts[0] = id.MetricName

	for _, n := range names {
		parts = append(parts, id.Dimensions[n])
	}

	return strings.Join(parts, " ")
}

// searchQuery is a parsed search expression: an optional metric schema and
// an optional boolean search term.
type searchQuery struct {
	hasSchema bool
	namespace string
	dims      []string
	term      searchExpr
}

type searchExpr interface {
	match(id driver.MetricIdentifier) bool
}

func (q *searchQuery) matches(id driver.MetricIdentifier) bool {
	if q.hasSchema {
		if id.Namespace != q.namespace {
			return false
		}

		if len(q.dims) > 0 && !sameNames(id.Dimensions, q.dims) {
			return false
		}
	}

	return q.term == nil || q.term.match(id)
}

// sameNames reports whether the dimension names are exactly want.
func sameNames(d map[string]string, want []string) bool {
	if len(d) != len(want) {
		return false
	}

	for _, n := range want {
		if _, ok := d[n]; !ok {
			return false
		}
	}

	return true
}

type (
	andExpr  struct{ l, r searchExpr }
	orExpr   struct{ l, r searchExpr }
	notExpr  struct{ x searchExpr }
	termExpr struct {
		property string // "" for a bare term
		value    string
		exact    bool
	}
)

func (e andExpr) match(id driver.MetricIdentifier) bool { return e.l.match(id) && e.r.match(id) }
func (e orExpr) match(id driver.MetricIdentifier) bool  { return e.l.match(id) || e.r.match(id) }
func (e notExpr) match(id driver.MetricIdentifier) bool { return !e.x.match(id) }

func (e termExpr) match(id driver.MetricIdentifier) bool {
	switch e.property {
	case "":
		if e.matchField(id.Namespace) || e.matchField(id.MetricName) {
			return true
		}

		for n, v := range id.Dimensions {
			if e.matchField(n) || e.matchField(v) {
				return true
			}
		}

		return false
	case "MetricName":
		return e.matchField(id.MetricName)
	case "Namespace":
		return e.matchField(id.Namespace)
	default:
		v, ok := id.Dimensions[e.property]

		return ok && e.matchField(v)
	}
}

func (e termExpr) matchField(field string) bool {
	if e.exact {
		return field == e.value
	}

	return tokensMatch(e.value, field)
}

// splitTokens cuts a name into lowercase tokens at camel-case humps, at
// letter and digit changes, and at characters that are not letters or digits.
// CustomCount1 gives custom, count and 1.
func splitTokens(s string) []string {
	var tokens []string

	var cur []rune

	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}

	runes := []rune(s)

	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}

		if len(cur) > 0 && boundary(runes, i) {
			flush()
		}

		cur = append(cur, r)
	}

	flush()

	return tokens
}

// boundary reports whether a new token starts at runes[i].
func boundary(runes []rune, i int) bool {
	prev, r := runes[i-1], runes[i]

	switch {
	case unicode.IsDigit(prev) != unicode.IsDigit(r):
		return true
	case unicode.IsLower(prev) && unicode.IsUpper(r):
		return true
	case unicode.IsUpper(prev) && unicode.IsUpper(r) && i+1 < len(runes) && unicode.IsLower(runes[i+1]):
		return true
	}

	return false
}

// tokensMatch reports whether a search term matches a name. A term of one
// token must be a token of the name, or its whole lowercase text. A term of
// several tokens must appear in a row. When it has no delimiter it must also
// match the name's letters and digits with the same case, so Count1 finds
// CustomCount1 and count1 does not.
func tokensMatch(raw, name string) bool {
	term := splitTokens(raw)
	if len(term) == 0 {
		return false
	}

	have := splitTokens(name)

	if len(term) == 1 {
		full := strings.ToLower(joinAlnum(name))
		if term[0] == full {
			return true
		}

		for _, t := range have {
			if t == term[0] {
				return true
			}
		}

		return false
	}

	if joinAlnum(raw) == raw && !strings.Contains(joinAlnum(name), raw) {
		return false
	}

	for i := 0; i+len(term) <= len(have); i++ {
		if equalTokens(have[i:i+len(term)], term) {
			return true
		}
	}

	return false
}

func equalTokens(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func joinAlnum(s string) string {
	var b strings.Builder

	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}

	return b.String()
}

// parseSearch parses the first argument of SEARCH().
func parseSearch(expr string) (*searchQuery, error) {
	if len(expr) > maxSearchLen {
		return nil, fmt.Errorf("%w: a search expression can have at most %d characters", errMathParse, maxSearchLen)
	}

	sp := &searchParser{in: []rune(expr)}
	q := &searchQuery{}

	if err := sp.parseSchema(q); err != nil {
		return nil, err
	}

	sp.skipSpace()

	if sp.eof() {
		if !q.hasSchema {
			return nil, fmt.Errorf("%w: a search expression needs a metric schema or a search term", errMathParse)
		}

		return q, nil
	}

	term, err := sp.parseOr()
	if err != nil {
		return nil, err
	}

	sp.skipSpace()

	if !sp.eof() {
		return nil, fmt.Errorf("%w: unexpected '%c' in the search expression", errMathParse, sp.in[sp.pos])
	}

	q.term = term

	return q, nil
}

type searchParser struct {
	in  []rune
	pos int
}

func (p *searchParser) eof() bool { return p.pos >= len(p.in) }

func (p *searchParser) skipSpace() {
	for !p.eof() && unicode.IsSpace(p.in[p.pos]) {
		p.pos++
	}
}

func (p *searchParser) peekIs(r rune) bool { return !p.eof() && p.in[p.pos] == r }

// parseSchema reads {Namespace, Dim1, Dim2} and an optional comma after it.
func (p *searchParser) parseSchema(q *searchQuery) error {
	p.skipSpace()

	if !p.peekIs('{') {
		return nil
	}

	p.pos++

	var names []string

	for {
		p.skipSpace()

		name, err := p.readName()
		if err != nil {
			return err
		}

		names = append(names, name)

		p.skipSpace()

		if p.peekIs(',') {
			p.pos++
			continue
		}

		if !p.peekIs('}') {
			return fmt.Errorf("%w: the metric schema is missing a closing brace", errMathParse)
		}

		p.pos++

		break
	}

	q.hasSchema, q.namespace, q.dims = true, names[0], names[1:]

	p.skipSpace()

	if p.peekIs(',') {
		p.pos++
	}

	return nil
}

// readName reads a schema name, which is quoted when it has special characters.
func (p *searchParser) readName() (string, error) {
	if p.peekIs('"') {
		return p.readQuoted()
	}

	start := p.pos

	for !p.eof() && !strings.ContainsRune(",} \t", p.in[p.pos]) {
		p.pos++
	}

	if p.pos == start {
		return "", fmt.Errorf("%w: the metric schema needs a namespace", errMathParse)
	}

	return string(p.in[start:p.pos]), nil
}

// readQuoted reads a double quoted string. A backslash escapes " \ ( and ).
func (p *searchParser) readQuoted() (string, error) {
	p.pos++

	var b strings.Builder

	for !p.eof() {
		c := p.in[p.pos]
		p.pos++

		switch {
		case c == '"':
			return b.String(), nil
		case c == '\\' && !p.eof():
			b.WriteRune(p.in[p.pos])

			p.pos++
		default:
			b.WriteRune(c)
		}
	}

	return "", fmt.Errorf("%w: a quoted string in the search expression is not closed", errMathParse)
}

func (p *searchParser) parseOr() (searchExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}

	for p.acceptWord("OR") {
		right, rerr := p.parseAnd()
		if rerr != nil {
			return nil, rerr
		}

		left = orExpr{left, right}
	}

	return left, nil
}

func (p *searchParser) parseAnd() (searchExpr, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}

	for {
		explicit := p.acceptWord("AND")

		p.skipSpace()

		if !explicit && (p.eof() || p.peekIs(')') || p.nextWordIs("OR")) {
			return left, nil
		}

		right, rerr := p.parseNot()
		if rerr != nil {
			return nil, rerr
		}

		left = andExpr{left, right}
	}
}

func (p *searchParser) parseNot() (searchExpr, error) {
	if p.acceptWord("NOT") {
		x, err := p.parseNot()

		return notExpr{x}, err
	}

	return p.parsePrimary()
}

func (p *searchParser) parsePrimary() (searchExpr, error) {
	p.skipSpace()

	if p.eof() {
		return nil, fmt.Errorf("%w: the search expression ends early", errMathParse)
	}

	if p.peekIs('(') {
		p.pos++

		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}

		p.skipSpace()

		if !p.peekIs(')') {
			return nil, fmt.Errorf("%w: the search expression is missing a closing parenthesis", errMathParse)
		}

		p.pos++

		return inner, nil
	}

	return p.parseTerm()
}

// parseTerm reads "exact", word, Property="exact" or Property=word.
func (p *searchParser) parseTerm() (searchExpr, error) {
	if p.peekIs('"') {
		v, err := p.readQuoted()

		return termExpr{value: v, exact: true}, err
	}

	word := p.readWord()
	if word == "" {
		return nil, fmt.Errorf("%w: unexpected '%c' in the search expression", errMathParse, p.in[p.pos])
	}

	if !p.peekIs('=') {
		return termExpr{value: word}, nil
	}

	p.pos++

	if p.peekIs('"') {
		v, err := p.readQuoted()

		return termExpr{property: word, value: v, exact: true}, err
	}

	v := p.readWord()
	if v == "" {
		return nil, fmt.Errorf("%w: the search property %s has no value", errMathParse, word)
	}

	return termExpr{property: word, value: v}, nil
}

// readWord reads an unquoted word, which ends at a space, parenthesis,
// quote or equals sign.
func (p *searchParser) readWord() string {
	start := p.pos

	for !p.eof() && !unicode.IsSpace(p.in[p.pos]) && !strings.ContainsRune("()\"=", p.in[p.pos]) {
		p.pos++
	}

	return string(p.in[start:p.pos])
}

// nextWordIs reports whether the next word is exactly w, without consuming it.
func (p *searchParser) nextWordIs(w string) bool {
	p.skipSpace()

	end := p.pos + len([]rune(w))
	if end > len(p.in) || string(p.in[p.pos:end]) != w {
		return false
	}

	return end == len(p.in) || unicode.IsSpace(p.in[end]) || p.in[end] == '(' || p.in[end] == ')'
}

// acceptWord consumes the operator word w. The operators are uppercase only.
func (p *searchParser) acceptWord(w string) bool {
	if !p.nextWordIs(w) {
		return false
	}

	p.pos += len([]rune(w))

	return true
}
