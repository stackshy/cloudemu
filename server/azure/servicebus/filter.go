package servicebus

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// messageProps is the subset of a Service Bus message that subscription rule
// filters evaluate against: the well-known system properties (the sys.*
// identifiers a SqlFilter references and the fields a CorrelationFilter
// matches) plus the sender's custom application properties (referenced by bare
// name, or a user. prefix, in a SqlFilter and by key in a CorrelationFilter's
// Properties). https://learn.microsoft.com/azure/service-bus-messaging/topic-filters
type messageProps struct {
	MessageID        string
	CorrelationID    string
	Label            string
	To               string
	ReplyTo          string
	SessionID        string
	ReplyToSessionID string
	ContentType      string
	// Custom holds the sender's user-defined application properties, keyed by
	// the header name they arrived under. Lookups are case-insensitive.
	Custom map[string]string
}

// lookupCustom resolves a user-defined property by name, case-insensitively
// (HTTP header canonicalization mangles the sender's casing), reporting whether
// the message carried it.
func lookupCustom(custom map[string]string, name string) (string, bool) {
	if v, ok := custom[name]; ok {
		return v, true
	}

	for k, v := range custom {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}

	return "", false
}

// rulesMatch reports whether a message matches at least one of a
// subscription's rules. Real Service Bus combines every filter-only rule with
// OR (https://learn.microsoft.com/azure/service-bus-messaging/topic-filters);
// rule actions that annotate/copy the message are not applied here. A
// subscription with no rules at all (shouldn't happen -- every subscription
// is seeded with $Default) imposes no filter.
func rulesMatch(rules []ruleProperties, props *messageProps) bool {
	if len(rules) == 0 {
		return true
	}

	for _, rule := range rules {
		if ruleMatches(&rule, props) {
			return true
		}
	}

	return false
}

func ruleMatches(rule *ruleProperties, props *messageProps) bool {
	if rule.FilterType == filterTypeCorrelation {
		return correlationMatches(rule.CorrelationFilter, props)
	}

	return sqlMatches(rule.SQLFilter, props)
}

// correlationMatches implements CorrelationFilter matching: every field the
// filter sets must equal the message's corresponding property (logical AND);
// unset fields impose no constraint. String comparison is case-sensitive, per
// the docs. User-defined Properties are matched against the message's custom
// application properties.
func correlationMatches(f *correlationFilter, p *messageProps) bool {
	if f == nil {
		return true
	}

	pairs := [...][2]string{
		{f.CorrelationID, p.CorrelationID},
		{f.MessageID, p.MessageID},
		{f.Label, p.Label},
		{f.To, p.To},
		{f.ReplyTo, p.ReplyTo},
		{f.SessionID, p.SessionID},
		{f.ReplyToSessionID, p.ReplyToSessionID},
		{f.ContentType, p.ContentType},
	}

	for _, pair := range pairs {
		want, got := pair[0], pair[1]
		if want != "" && want != got {
			return false
		}
	}

	for name, want := range f.Properties {
		if got, ok := lookupCustom(p.Custom, name); !ok || got != want {
			return false
		}
	}

	return true
}

// sqlProp looks up a message's value for a sys.* SQL filter identifier,
// case-insensitively, reporting whether the identifier is one this evaluator
// understands.
func sqlProp(field string, p *messageProps) (string, bool) {
	switch {
	case strings.EqualFold(field, "CorrelationId"):
		return p.CorrelationID, true
	case strings.EqualFold(field, "MessageId"):
		return p.MessageID, true
	case strings.EqualFold(field, "Label"):
		return p.Label, true
	case strings.EqualFold(field, "To"):
		return p.To, true
	case strings.EqualFold(field, "ReplyTo"):
		return p.ReplyTo, true
	case strings.EqualFold(field, "SessionId"):
		return p.SessionID, true
	case strings.EqualFold(field, "ReplyToSessionId"):
		return p.ReplyToSessionID, true
	case strings.EqualFold(field, "ContentType"):
		return p.ContentType, true
	default:
		return "", false
	}
}

// sqlMatches evaluates a SqlFilter's expression against a message. The grammar
// is a recursive-descent one: an expression is OR-of-AND of terms, where a term
// is a parenthesized sub-expression or a comparison clause. So OR/AND
// precedence and arbitrarily nested parentheses --
// "(sys.Label='a' OR sys.Label='b') AND sys.To='x'" -- evaluate correctly. A
// clause is "<field> <op> <value>", where op is one of =, !=, <>, <, >, <=, >=;
// field is a sys.<Name> system property, or a bare/user.<Name> custom
// application property; and value is a quoted string or a numeric literal.
// Boolean literals (1=1, 1=0, true, false) work as-is.
//
// Beyond comparisons the grammar also implements the common Service Bus set
// predicates: "<field> LIKE '<pattern>'" / "NOT LIKE" (with % matching any run
// and _ a single character, case-sensitive), "<field> IN (list)" / "NOT IN",
// "<field> IS NULL" / "IS NOT NULL", and "EXISTS(prop)" / "NOT EXISTS(prop)".
//
// The no-drop invariant: anything this evaluator cannot fully parse (an
// unbalanced paren, an unterminated string, an unsupported operator, arithmetic,
// other malformed syntax, or an unrecognized sys.* identifier) is treated as
// satisfied rather than silently dropping a message a real broker would deliver
// -- it can only ever over-deliver. A well-formed comparison that legitimately
// fails (or references an absent custom property) still excludes the message.
//
// DEFER: arithmetic and LIKE's ESCAPE clause are not implemented; % and _ are
// always wildcards (no literal-wildcard matching). A clause using them falls
// back to the no-drop match=true path.
func sqlMatches(f *sqlFilter, p *messageProps) bool {
	if f == nil {
		return true
	}

	return evalSQLExpression(f.SQLExpression, p)
}

func evalSQLExpression(expr string, p *messageProps) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return true
	}

	toks, ok := tokenizeSQL(expr)
	if !ok || len(toks) == 0 {
		return true // unterminated string / nothing to evaluate -> no-drop
	}

	parser := &sqlParser{toks: toks, props: p}

	val, ok := parser.parseExpr()
	if !ok || parser.pos != len(toks) {
		return true // parse error or trailing tokens -> no-drop
	}

	return val
}

// sqlTokenKind classifies a lexical token of a SqlFilter expression.
type sqlTokenKind int

const (
	tokEOF sqlTokenKind = iota
	tokAtom
	tokLParen
	tokRParen
	tokAnd
	tokOr
)

type sqlToken struct {
	kind sqlTokenKind
	text string // set only for tokAtom
}

// tokenizeSQL lexes a SqlFilter expression into structural tokens: parentheses,
// the AND/OR keywords, and opaque atoms (identifiers, operators, literals). A
// quoted string literal is a single atom, so parentheses, whitespace and the
// AND/OR keywords inside it are not treated as structure. ok=false only for an
// unterminated quote, which the caller maps to the no-drop path.
func tokenizeSQL(expr string) ([]sqlToken, bool) {
	var toks []sqlToken

	i := 0
	for i < len(expr) {
		switch c := expr[i]; c {
		case ' ', '\t', '\n', '\r':
			i++
		case '(':
			toks = append(toks, sqlToken{kind: tokLParen})
			i++
		case ')':
			toks = append(toks, sqlToken{kind: tokRParen})
			i++
		case '\'', '"':
			tok, next, ok := scanSQLString(expr, i, c)
			if !ok {
				return nil, false // unterminated string literal
			}

			toks = append(toks, tok)
			i = next
		default:
			word, next := scanSQLWord(expr, i)
			toks = append(toks, classifyWord(word))
			i = next
		}
	}

	return toks, true
}

// scanSQLString reads a quoted string literal beginning at i (opened by quote),
// returning it as one atom token and the index past its closing quote.
// ok=false when the closing quote is missing.
func scanSQLString(expr string, i int, quote byte) (tok sqlToken, next int, ok bool) {
	rel := strings.IndexByte(expr[i+1:], quote)
	if rel < 0 {
		return sqlToken{}, 0, false
	}

	closing := i + 1 + rel

	return sqlToken{kind: tokAtom, text: expr[i : closing+1]}, closing + 1, true
}

// scanSQLWord reads a maximal run of non-structural, non-space characters
// starting at i, returning the word and the index past it.
func scanSQLWord(expr string, i int) (word string, next int) {
	j := i
	for j < len(expr) {
		switch expr[j] {
		case ' ', '\t', '\n', '\r', '(', ')', '\'', '"':
			return expr[i:j], j
		}

		j++
	}

	return expr[i:j], j
}

// classifyWord maps a bare word to an AND/OR keyword token or an opaque atom.
func classifyWord(word string) sqlToken {
	switch {
	case strings.EqualFold(word, "AND"):
		return sqlToken{kind: tokAnd}
	case strings.EqualFold(word, "OR"):
		return sqlToken{kind: tokOr}
	default:
		return sqlToken{kind: tokAtom, text: word}
	}
}

// sqlParser is a recursive-descent parser/evaluator over a token stream.
type sqlParser struct {
	toks  []sqlToken
	pos   int
	props *messageProps
}

func (sp *sqlParser) peek() sqlTokenKind {
	if sp.pos >= len(sp.toks) {
		return tokEOF
	}

	return sp.toks[sp.pos].kind
}

// parseExpr parses an OR of AND-groups. It reports ok=false on any structural
// error so the caller can apply the no-drop invariant.
func (sp *sqlParser) parseExpr() (val, ok bool) {
	return sp.parseBinary(tokOr, sp.parseAndGroup, func(a, b bool) bool { return a || b })
}

// parseAndGroup parses an AND of terms.
func (sp *sqlParser) parseAndGroup() (val, ok bool) {
	return sp.parseBinary(tokAnd, sp.parseTerm, func(a, b bool) bool { return a && b })
}

// parseBinary parses a left-associative chain of sub-productions joined by the
// given keyword, folding results with combine.
func (sp *sqlParser) parseBinary(kw sqlTokenKind, sub func() (bool, bool), combine func(a, b bool) bool) (val, ok bool) {
	val, ok = sub()
	if !ok {
		return false, false
	}

	for sp.peek() == kw {
		sp.pos++

		rhs, rhsOK := sub()
		if !rhsOK {
			return false, false
		}

		val = combine(val, rhs)
	}

	return val, true
}

// parseTerm parses a parenthesized sub-expression or a single clause (a maximal
// run of atom tokens), including the IN/EXISTS set predicates whose value list
// follows in parentheses.
func (sp *sqlParser) parseTerm() (val, ok bool) {
	if sp.peek() == tokLParen {
		sp.pos++

		val, ok = sp.parseExpr()
		if !ok || sp.peek() != tokRParen {
			return false, false // empty/malformed group or unbalanced paren
		}

		sp.pos++

		return val, true
	}

	if sp.peek() != tokAtom {
		return false, false
	}

	parts := sp.collectAtoms()

	if sp.peek() == tokLParen && expectsParenList(parts) {
		list, listOK := sp.parseParenList()
		if !listOK {
			return false, false
		}

		return evalParenClause(parts, list, sp.props), true
	}

	return evalClauseParts(parts, sp.props), true
}

// collectAtoms consumes a maximal run of atom tokens.
func (sp *sqlParser) collectAtoms() []string {
	var parts []string

	for sp.peek() == tokAtom {
		parts = append(parts, sp.toks[sp.pos].text)
		sp.pos++
	}

	return parts
}

// expectsParenList reports whether an atom run is the head of an IN or EXISTS
// predicate whose value list is the parenthesized group that follows.
func expectsParenList(parts []string) bool {
	if len(parts) == 0 {
		return false
	}

	last := parts[len(parts)-1]

	return strings.EqualFold(last, "IN") || strings.EqualFold(last, "EXISTS")
}

// parseParenList consumes "( a , b , ... )", returning the (comma-separated)
// atom values inside. A quoted literal stays intact; unquoted atoms are split on
// commas so "(1,2)" and "(1, 2)" both yield two members.
func (sp *sqlParser) parseParenList() (list []string, ok bool) {
	sp.pos++ // consume '('

	for sp.peek() == tokAtom {
		list = append(list, splitListAtom(sp.toks[sp.pos].text)...)
		sp.pos++
	}

	if sp.peek() != tokRParen {
		return nil, false
	}

	sp.pos++

	if len(list) == 0 {
		return nil, false
	}

	return list, true
}

// splitListAtom breaks one list atom into its comma-separated members, keeping a
// quoted literal whole (a comma inside quotes is data, not a separator).
func splitListAtom(atom string) []string {
	if isQuotedLiteral(atom) {
		return []string{atom}
	}

	var out []string

	for _, piece := range strings.Split(atom, ",") {
		if piece = strings.TrimSpace(piece); piece != "" {
			out = append(out, piece)
		}
	}

	return out
}

// isQuotedLiteral reports whether s is wrapped in a matching pair of quotes.
func isQuotedLiteral(s string) bool {
	if len(s) < minQuotedLiteralLen {
		return false
	}

	q := s[0]

	return (q == '\'' || q == '"') && s[len(s)-1] == q
}

// SQL comparison operators the filter grammar understands.
const (
	opEqual        = "="
	opNotEqual     = "!="
	opNotEqualAnsi = "<>"
	opLess         = "<"
	opGreater      = ">"
	opLessEqual    = "<="
	opGreaterEqual = ">="
)

// evalClauseParts evaluates a clause given as its atom slice (so quoted values
// keep their internal spaces). It handles the LIKE and IS NULL predicates, then
// falls back to the operator-comparison path.
func evalClauseParts(parts []string, p *messageProps) bool {
	if v, handled := evalLikeParts(parts, p); handled {
		return v
	}

	if v, handled := evalIsNullParts(parts, p); handled {
		return v
	}

	return evalSQLClause(strings.Join(parts, " "), p)
}

// evalLikeParts evaluates "<field> LIKE '<pattern>'" and its NOT form. handled
// is false when the clause has no LIKE keyword so other paths can try it.
func evalLikeParts(parts []string, p *messageProps) (val, handled bool) {
	i := indexFold(parts, "LIKE")
	if i < 0 {
		return false, false
	}

	negate := i >= 1 && strings.EqualFold(parts[i-1], "NOT")

	fieldEnd := i
	if negate {
		fieldEnd = i - 1
	}

	// A well-formed LIKE is "<field> [NOT] LIKE <pattern>" with exactly one
	// pattern atom; anything else is malformed, so keep the no-drop match.
	if fieldEnd < 1 || i+2 != len(parts) {
		return true, true
	}

	field := strings.Join(parts[:fieldEnd], " ")

	got, present, recognized := resolveSQLField(field, p)
	if !recognized {
		return true, true
	}

	if !present {
		return negate, true // absent value: LIKE false, NOT LIKE true
	}

	return sqlLike(got, unquoteSQL(parts[i+1])) != negate, true
}

// evalIsNullParts evaluates "<field> IS NULL" and "<field> IS NOT NULL".
func evalIsNullParts(parts []string, p *messageProps) (val, handled bool) {
	i := indexFold(parts, "IS")
	if i < 1 {
		return false, false
	}

	negate, ok := parseIsNullTail(parts[i+1:])
	if !ok {
		return false, false
	}

	field := strings.Join(parts[:i], " ")

	_, present, recognized := resolveSQLField(field, p)
	if !recognized {
		return true, true
	}

	// IS NULL is true when the property is absent; IS NOT NULL when present.
	isNull := !present

	return isNull != negate, true
}

// parseIsNullTail matches the "NULL" / "NOT NULL" tail of an IS predicate,
// reporting whether it negates (IS NOT NULL) and whether it matched at all.
func parseIsNullTail(rest []string) (negate, ok bool) {
	switch {
	case len(rest) == 1 && strings.EqualFold(rest[0], "NULL"):
		return false, true
	case len(rest) == minQuotedLiteralLen && strings.EqualFold(rest[0], "NOT") && strings.EqualFold(rest[1], "NULL"):
		return true, true
	default:
		return false, false
	}
}

// evalParenClause evaluates an IN or EXISTS predicate whose value list has
// already been parsed from the following parentheses.
func evalParenClause(parts, list []string, p *messageProps) bool {
	if strings.EqualFold(parts[len(parts)-1], "EXISTS") {
		return evalExists(parts, list, p)
	}

	return evalIn(parts, list, p)
}

// evalExists evaluates "EXISTS(prop)" / "NOT EXISTS(prop)": a presence test on
// the single listed property.
func evalExists(parts, list []string, p *messageProps) bool {
	if len(list) != 1 {
		return true // malformed -> no-drop
	}

	negate := len(parts) >= minQuotedLiteralLen && strings.EqualFold(parts[len(parts)-2], "NOT")

	_, present, recognized := resolveSQLField(list[0], p)
	if !recognized {
		return true
	}

	return present != negate
}

// evalIn evaluates "<field> IN (list)" / "NOT IN": a membership test of the
// field's value against the (numeric-aware) list.
func evalIn(parts, list []string, p *messageProps) bool {
	negate := len(parts) >= minQuotedLiteralLen && strings.EqualFold(parts[len(parts)-2], "NOT")

	got, present, recognized := resolveSQLField(parts[0], p)
	if !recognized {
		return true
	}

	member := present && inList(got, list)

	return member != negate
}

// inList reports whether got equals any list member, comparing numerically when
// both sides parse as numbers (like the = operator) and lexically otherwise.
func inList(got string, list []string) bool {
	for _, item := range list {
		if sqlEqual(got, unquoteSQL(item)) {
			return true
		}
	}

	return false
}

// indexFold returns the index of the first part equal to word (case-insensitive)
// or -1.
func indexFold(parts []string, word string) int {
	for i, part := range parts {
		if strings.EqualFold(part, word) {
			return i
		}
	}

	return -1
}

// sqlLike reports whether value matches a Service Bus LIKE pattern, where %
// matches any run of characters (including none) and _ matches exactly one.
// Matching is case-sensitive, per Service Bus.
func sqlLike(value, pattern string) bool {
	v := []rune(value)
	pat := []rune(pattern)

	vi, pi := 0, 0
	star, mark := -1, 0

	for vi < len(v) {
		switch {
		case pi < len(pat) && (pat[pi] == '_' || pat[pi] == v[vi]):
			vi++
			pi++
		case pi < len(pat) && pat[pi] == '%':
			star, mark = pi, vi
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			vi = mark
		default:
			return false
		}
	}

	for pi < len(pat) && pat[pi] == '%' {
		pi++
	}

	return pi == len(pat)
}

// evalSQLClause evaluates one comparison clause, upholding the no-drop
// invariant for anything it cannot parse or resolve.
func evalSQLClause(clause string, p *messageProps) bool {
	clause = strings.TrimSpace(clause)

	switch strings.ToLower(clause) {
	case "true":
		return true
	case "false":
		return false
	}

	field, op, rawVal, ok := parseSQLClause(clause)
	if !ok {
		return true
	}

	// A literal left-hand side (the boolean-filter tautologies 1=1 / 1=0, or a
	// quoted constant) is compared directly rather than looked up as a property.
	if lit, isLit := sqlLiteral(field); isLit {
		return compareSQL(op, lit, rawVal)
	}

	got, present, recognized := resolveSQLField(field, p)
	if !recognized {
		return true
	}

	if !present {
		return false
	}

	return compareSQL(op, got, rawVal)
}

// sqlLiteral reports whether a clause's left-hand side is itself a literal (a
// numeric constant or a quoted string) rather than a property reference,
// returning its unquoted value.
func sqlLiteral(field string) (string, bool) {
	if _, err := strconv.ParseFloat(field, floatBitSize); err == nil {
		return field, true
	}

	if len(field) >= minQuotedLiteralLen {
		q := field[0]
		if (q == '\'' || q == '"') && field[len(field)-1] == q {
			return field[1 : len(field)-1], true
		}
	}

	return "", false
}

// parseSQLClause splits a clause into its field, comparison operator and raw
// value. It reads the operator greedily so "<=", ">=", "!=" and "<>" are not
// mistaken for their single-character prefixes. A lone "!" is not an operator.
func parseSQLClause(clause string) (field, op, value string, ok bool) {
	i := strings.IndexAny(clause, "=<>!")
	if i < 0 {
		return "", "", "", false
	}

	op = clause[i : i+1]

	if i+1 < len(clause) {
		switch clause[i : i+2] {
		case opLessEqual, opGreaterEqual, opNotEqual, opNotEqualAnsi:
			op = clause[i : i+2]
		}
	}

	if op == "!" {
		return "", "", "", false
	}

	field = strings.TrimSpace(clause[:i])
	value = strings.TrimSpace(clause[i+len(op):])

	if field == "" || value == "" {
		return "", "", "", false
	}

	return field, op, value, true
}

// resolveSQLField resolves a clause's field to its message value. A sys.<Name>
// identifier reads a system property (recognized=false for an unknown one, so
// the caller upholds the no-drop invariant); anything else is a custom
// application property, present only when the message carried it.
func resolveSQLField(field string, p *messageProps) (val string, present, recognized bool) {
	if rest, ok := cutPrefixFold(field, "sys."); ok {
		v, known := sqlProp(rest, p)
		if !known {
			return "", false, false
		}

		return v, true, true
	}

	name := field
	if rest, ok := cutPrefixFold(field, "user."); ok {
		name = rest
	}

	v, ok := lookupCustom(p.Custom, name)

	return v, ok, true
}

// compareSQL evaluates a parsed comparison. Both equality and relational
// operators fall back to lexical string compare when the operands aren't both
// numeric, matching Service Bus SQL semantics for string/date operands.
func compareSQL(op, got, rawVal string) bool {
	want := unquoteSQL(rawVal)

	switch op {
	case opEqual:
		return sqlEqual(got, want)
	case opNotEqual, opNotEqualAnsi:
		return !sqlEqual(got, want)
	case opLess, opGreater, opLessEqual, opGreaterEqual:
		return sqlRelational(op, got, want)
	default:
		return true
	}
}

func sqlEqual(got, want string) bool {
	if g, w, ok := twoFloats(got, want); ok {
		return g == w
	}

	return got == want
}

func sqlRelational(op, got, want string) bool {
	if g, w, ok := twoFloats(got, want); ok {
		return applyRelational(op, g, w)
	}

	// Non-numeric operands (strings/dates) compare lexically, like real
	// Service Bus, so they deliver instead of being silently dropped.
	return applyRelational(op, float64(strings.Compare(got, want)), 0)
}

// applyRelational applies a relational operator to two ordered values, where a
// negative/zero/positive first argument mirrors strings.Compare's convention.
func applyRelational(op string, a, b float64) bool {
	switch op {
	case opLess:
		return a < b
	case opGreater:
		return a > b
	case opLessEqual:
		return a <= b
	case opGreaterEqual:
		return a >= b
	default:
		return false
	}
}

// floatBitSize is the precision strconv.ParseFloat parses SQL numeric literals at.
const floatBitSize = 64

// twoFloats parses both operands as numbers, reporting ok=false if either isn't.
func twoFloats(a, b string) (x, y float64, ok bool) {
	x, err := strconv.ParseFloat(a, floatBitSize)
	if err != nil {
		return 0, 0, false
	}

	y, err = strconv.ParseFloat(b, floatBitSize)
	if err != nil {
		return 0, 0, false
	}

	return x, y, true
}

// unquoteSQL strips a matching pair of single or double quotes from a string
// literal, leaving unquoted (numeric/bareword) values untouched.
func unquoteSQL(raw string) string {
	if len(raw) >= minQuotedLiteralLen {
		q := raw[0]
		if (q == '\'' || q == '"') && raw[len(raw)-1] == q {
			return raw[1 : len(raw)-1]
		}
	}

	return raw
}

// minQuotedLiteralLen is the shortest a quoted SQL string literal can be: two
// matching quote characters around an empty string (an empty pair of quotes).
const minQuotedLiteralLen = 2

// cutPrefixFold cuts a case-insensitive prefix from s, reporting whether it matched.
func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}

	return "", false
}

// defaultLockDurationSeconds is the peek-lock visibility window a queue or
// subscription gets when its LockDuration property is absent, matching
// Service Bus' documented PT1M default.
const defaultLockDurationSeconds = 60

// lockDurationSeconds converts an ISO-8601 duration -- the subset Service
// Bus' LockDuration property uses, e.g. "PT30S", "PT1M", "PT1M30S" -- to
// whole seconds, defaulting to defaultLockDurationSeconds when s is empty or
// not in that shape.
func lockDurationSeconds(s string) int {
	rest, ok := strings.CutPrefix(s, "PT")
	if !ok {
		return defaultLockDurationSeconds
	}

	total := 0

	for _, unit := range [...]struct {
		suffix byte
		mult   int
	}{{'H', 3600}, {'M', 60}, {'S', 1}} {
		idx := strings.IndexByte(rest, unit.suffix)
		if idx < 0 {
			continue
		}

		n, err := strconv.Atoi(rest[:idx])
		if err != nil {
			return defaultLockDurationSeconds
		}

		total += n * unit.mult
		rest = rest[idx+1:]
	}

	if total <= 0 {
		return defaultLockDurationSeconds
	}

	return total
}

// dupDetectionWindow converts a duplicateDetectionHistoryTimeWindow ISO-8601
// duration to a Duration, falling back to Service Bus' 10-minute default for an
// empty or unparseable value.
func dupDetectionWindow(s string) time.Duration {
	if s == "" {
		return defaultDupDetectionWindowDuration
	}

	secs := ttlSecondsFromISO(s)
	if secs <= 0 {
		return defaultDupDetectionWindowDuration
	}

	return time.Duration(secs) * time.Second
}

// defaultDupDetectionWindowDuration mirrors defaultDupDetectionISO ("PT10M") as
// a Duration for the data-plane dedup window passed to the backing store.
const defaultDupDetectionWindowDuration = 10 * time.Minute

// maxDurationSeconds is the longest time.Duration in whole seconds. A longer TTL
// never runs out.
const maxDurationSeconds = int(math.MaxInt64 / time.Second)

// secondsPerDay is the whole-seconds length of the ISO-8601 date component "D".
const secondsPerDay = 86400

// ttlSecondsFromISO converts a DefaultMessageTimeToLive ISO-8601 duration
// (e.g. "PT5S", "PT1M", "P1DT2H") to whole seconds, returning 0 for "no TTL":
// an empty value, the effectively-unlimited maxTimeToLive sentinel, or anything
// it cannot cleanly parse (fractional seconds, weeks/months/years). Only the
// day/hour/minute/second subset Service Bus emits is supported.
func ttlSecondsFromISO(s string) int {
	if s == "" || s == maxTimeToLive {
		return 0
	}

	rest, ok := strings.CutPrefix(s, "P")
	if !ok {
		return 0
	}

	datePart, timePart := rest, ""
	if i := strings.IndexByte(rest, 'T'); i >= 0 {
		datePart, timePart = rest[:i], rest[i+1:]
	}

	days, ok := scanDurationField(datePart, 'D')
	if !ok {
		return 0
	}

	secs, ok := scanTimeComponents(timePart)
	if !ok {
		return 0
	}

	total := min(min(days, maxDurationSeconds)*secondsPerDay+secs, maxDurationSeconds)
	if total <= 0 {
		return 0
	}

	return total
}

// scanTimeComponents sums the H/M/S components of an ISO-8601 duration's time
// part, reporting ok=false if any leftover text remains (an unsupported unit).
func scanTimeComponents(timePart string) (int, bool) {
	total := 0

	for _, unit := range [...]struct {
		suffix byte
		mult   int
	}{{'H', 3600}, {'M', 60}, {'S', 1}} {
		idx := strings.IndexByte(timePart, unit.suffix)
		if idx < 0 {
			continue
		}

		n, err := strconv.Atoi(timePart[:idx])
		if err != nil {
			return 0, false
		}

		total += min(n, maxDurationSeconds) * unit.mult
		timePart = timePart[idx+1:]
	}

	if timePart != "" {
		return 0, false
	}

	return total, true
}

// scanDurationField reads the integer preceding suffix in part, returning (0,
// true) when the suffix is absent and (0, false) when the number won't parse.
func scanDurationField(part string, suffix byte) (int, bool) {
	idx := strings.IndexByte(part, suffix)
	if idx < 0 {
		return 0, true
	}

	n, err := strconv.Atoi(part[:idx])
	if err != nil {
		return 0, false
	}

	return n, true
}
