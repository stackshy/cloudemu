package cosmossql

import (
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	opAnd       = "AND"
	opOr        = "OR"
	opNot       = "NOT"
	opBangEqual = "!="
	opNotEqual  = "<>"
	opLessEq    = "<="
	opGreaterEq = ">="

	aggCount = "COUNT"
	aggSum   = "SUM"
	aggAvg   = "AVG"
	aggMin   = "MIN"
	aggMax   = "MAX"
)

// Parse parses a Cosmos SQL query. params resolves @name placeholders (already
// native values). It returns a cerrors.InvalidArgument error on malformed or
// unsupported input.
func Parse(query string, params map[string]any) (*Statement, error) {
	toks, err := lex(query)
	if err != nil {
		return nil, err
	}

	p := &parser{toks: toks, params: params}

	stmt, err := p.parseStatementMode(false)
	if err != nil {
		return nil, err
	}

	if p.peek().kind != tEOF {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unexpected trailing token %q", p.peek().text)
	}

	for _, use := range p.paths {
		if !use.resolved() {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Identifier '%s' could not be resolved", rootAlias(use.path))
		}
	}

	return stmt, nil
}

// Projections precede FROM, so resolve names after all enclosing queries are parsed.
type queryScope struct {
	stmt  *Statement
	outer *queryScope
}

type pathUse struct {
	scope *queryScope
	path  *PathExpr
}

func (u pathUse) resolved() bool {
	name := rootAlias(u.path)
	if len(u.path.Parts) == 1 && strings.EqualFold(name, "undefined") {
		return true
	}

	for scope := u.scope; scope != nil; scope = scope.outer {
		stmt := scope.stmt
		if stmt.From.InExpr == u.path && scope.outer == nil {
			return true
		}

		if name == stmt.From.Alias {
			return true
		}

		for _, join := range stmt.Joins {
			if name == join.Alias {
				return true
			}
		}
	}

	return false
}

type parser struct {
	toks   []token
	pos    int
	params map[string]any
	alias  string
	scope  *queryScope
	paths  []pathUse
}

func (p *parser) peek() token { return p.toks[p.pos] }

func (p *parser) peekAt(offset int) token {
	idx := p.pos + offset
	if idx >= len(p.toks) {
		return token{kind: tEOF}
	}

	return p.toks[idx]
}

func (p *parser) next() token {
	t := p.toks[p.pos]

	if p.pos < len(p.toks)-1 {
		p.pos++
	}

	return t
}

// keyword reports whether the current token is the identifier kw (case-insensitive).
func (p *parser) keyword(kw string) bool {
	t := p.peek()
	return t.kind == tIdent && strings.EqualFold(t.text, kw)
}

func (p *parser) keywordAt(offset int, kw string) bool {
	t := p.peekAt(offset)
	return t.kind == tIdent && strings.EqualFold(t.text, kw)
}

// accept consumes the current token when it is the keyword kw.
func (p *parser) accept(kw string) bool {
	if p.keyword(kw) {
		p.next()
		return true
	}

	return false
}

func (p *parser) expectKind(k tokKind, what string) error {
	if p.peek().kind != k {
		return cerrors.Newf(cerrors.InvalidArgument, "expected %s but found %q", what, p.peek().text)
	}

	p.next()

	return nil
}

func (p *parser) parseStatementMode(allowNoFrom bool) (*Statement, error) {
	if !p.accept("SELECT") {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "expected SELECT but found %q", p.peek().text)
	}

	stmt := &Statement{Limit: -1}
	p.scope = &queryScope{stmt: stmt, outer: p.scope}

	defer func() { p.scope = p.scope.outer }()

	stmt.Distinct = p.accept("DISTINCT")

	if p.accept("TOP") {
		n, err := p.parseIntToken()
		if err != nil {
			return nil, err
		}

		stmt.Top = n
	}

	proj, err := p.parseProjection()
	if err != nil {
		return nil, err
	}

	if ferr := p.parseFromAndJoins(stmt, allowNoFrom); ferr != nil {
		return nil, ferr
	}

	savedAlias := p.alias
	p.alias = stmt.From.Alias

	defer func() { p.alias = savedAlias }()

	if terr := p.parseTail(stmt); terr != nil {
		return nil, terr
	}

	stmt.Proj = proj

	if verr := validateAndFinalize(stmt); verr != nil {
		return nil, verr
	}

	p.stripProjection(&stmt.Proj)

	return stmt, nil
}

func (p *parser) parseFromAndJoins(stmt *Statement, allowNoFrom bool) error {
	if allowNoFrom && !p.keyword("FROM") {
		return nil
	}

	from, err := p.parseFrom()
	if err != nil {
		return err
	}

	stmt.From = from

	seen := map[string]bool{from.Alias: true}

	for p.accept("JOIN") {
		j, jerr := p.parseJoin()
		if jerr != nil {
			return jerr
		}

		if seen[j.Alias] {
			return cerrors.Newf(cerrors.InvalidArgument, "duplicate alias %q in JOIN", j.Alias)
		}

		seen[j.Alias] = true

		stmt.Joins = append(stmt.Joins, j)
	}

	return nil
}

// parseTail parses the optional WHERE, GROUP BY, ORDER BY, and OFFSET/LIMIT clauses.
func (p *parser) parseTail(stmt *Statement) error {
	if p.accept("WHERE") {
		pred, err := p.parsePredicate()
		if err != nil {
			return err
		}

		stmt.WhereExpr = pred
	}

	if p.accept("GROUP") {
		if err := p.parseGroupBy(stmt); err != nil {
			return err
		}
	}

	if p.accept("ORDER") {
		if err := p.parseOrderBy(stmt); err != nil {
			return err
		}
	}

	return p.parseOffsetLimit(stmt)
}

func (p *parser) parseFrom() (FromClause, error) {
	if !p.accept("FROM") {
		return FromClause{}, cerrors.Newf(cerrors.InvalidArgument, "expected FROM but found %q", p.peek().text)
	}

	if p.peek().kind != tIdent {
		return FromClause{}, cerrors.Newf(cerrors.InvalidArgument, "expected a container alias but found %q", p.peek().text)
	}

	fc := FromClause{Alias: p.next().text}

	if p.accept("IN") {
		inExpr, err := p.parseValueExpr()
		if err != nil {
			return FromClause{}, err
		}

		fc.InExpr = inExpr
	}

	return fc, nil
}

func (p *parser) parseJoin() (JoinClause, error) {
	if p.peek().kind != tIdent {
		return JoinClause{}, cerrors.Newf(cerrors.InvalidArgument, "expected a JOIN alias but found %q", p.peek().text)
	}

	jc := JoinClause{Alias: p.next().text}

	if !p.accept("IN") {
		return JoinClause{}, cerrors.Newf(cerrors.InvalidArgument, "expected IN after JOIN alias %q", jc.Alias)
	}

	inExpr, err := p.parseValueExpr()
	if err != nil {
		return JoinClause{}, err
	}

	jc.InExpr = inExpr

	return jc, nil
}

func (p *parser) parseGroupBy(stmt *Statement) error {
	if !p.accept("BY") {
		return cerrors.Newf(cerrors.InvalidArgument, "expected BY after GROUP but found %q", p.peek().text)
	}

	for {
		e, err := p.parseValueExpr()
		if err != nil {
			return err
		}

		stmt.GroupBy = append(stmt.GroupBy, e)

		if p.peek().kind != tComma {
			return nil
		}

		p.next()
	}
}

func (p *parser) parseOrderBy(stmt *Statement) error {
	if !p.accept("BY") {
		return cerrors.Newf(cerrors.InvalidArgument, "expected BY after ORDER but found %q", p.peek().text)
	}

	for {
		e, err := p.parseValueExpr()
		if err != nil {
			return err
		}

		term := OrderTerm{Expr: e}
		if segs := simplePath(e); segs != nil {
			term.Path = p.strip(segs)
		}

		if p.accept("DESC") {
			term.Desc = true
		} else {
			p.accept("ASC")
		}

		stmt.OrderBy = append(stmt.OrderBy, term)

		if p.peek().kind != tComma {
			return nil
		}

		p.next()
	}
}

func (p *parser) parseOffsetLimit(stmt *Statement) error {
	if !p.accept("OFFSET") {
		return nil
	}

	off, err := p.parseIntToken()
	if err != nil {
		return err
	}

	stmt.Offset = off

	if !p.accept("LIMIT") {
		return cerrors.New(cerrors.InvalidArgument, "OFFSET must be followed by LIMIT")
	}

	lim, err := p.parseIntToken()
	if err != nil {
		return err
	}

	stmt.Limit = lim

	return nil
}

func (p *parser) parseIntToken() (int, error) {
	if p.peek().kind != tNumber {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "expected a number but found %q", p.peek().text)
	}

	tok := p.next().text

	n, err := strconv.Atoi(tok)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid integer %q", tok)
	}

	if n < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "expected a non-negative number but found %q", tok)
	}

	return n, nil
}

func validateAndFinalize(stmt *Statement) error {
	if stmt.Proj.Kind == ProjStar && len(stmt.Joins) > 0 {
		return cerrors.New(cerrors.InvalidArgument, "SELECT * is not valid with JOIN")
	}

	if len(stmt.GroupBy) > 0 {
		if len(stmt.OrderBy) > 0 {
			return cerrors.New(cerrors.InvalidArgument, "GROUP BY cannot be combined with ORDER BY")
		}

		return validateGroupByProjection(stmt)
	}

	if stmt.Proj.Kind == ProjValue {
		return finalizeValueProjection(stmt)
	}

	if stmt.Proj.Kind != ProjFields {
		return nil
	}

	if len(stmt.Proj.Fields) == 1 && stmt.Proj.Fields[0].Alias == "" {
		if agg, ok := simpleAggregate(stmt.Proj.Fields[0].Expr); ok {
			stmt.Proj = Projection{
				Kind:      ProjAggregate,
				Aggregate: agg,
				ValueExpr: stmt.Proj.Fields[0].Expr,
				Bare:      true,
			}

			return nil
		}
	}

	return validateNoMixedAggregates(stmt)
}

func finalizeValueProjection(stmt *Statement) error {
	if agg, ok := simpleAggregate(stmt.Proj.ValueExpr); ok {
		stmt.Proj = Projection{
			Kind:      ProjAggregate,
			Aggregate: agg,
			ValueExpr: stmt.Proj.ValueExpr,
			Bare:      false,
		}

		return nil
	}

	if stmt.HasAggregates() && hasUnaggregatedPath(stmt.Proj.ValueExpr) {
		return cerrors.New(cerrors.InvalidArgument,
			"SELECT cannot mix aggregates and non-aggregated fields without GROUP BY")
	}

	return nil
}

func validateGroupByProjection(stmt *Statement) error {
	if stmt.Proj.Kind == ProjStar {
		return cerrors.New(cerrors.InvalidArgument, "SELECT * is not valid with GROUP BY")
	}

	if stmt.Proj.Kind == ProjValue {
		if !isValidGroupedExpr(stmt.Proj.ValueExpr, stmt.GroupBy) {
			return cerrors.New(cerrors.InvalidArgument,
				"SELECT expression is not part of GROUP BY or an aggregate")
		}

		return nil
	}

	for i := range stmt.Proj.Fields {
		if !isValidGroupedExpr(stmt.Proj.Fields[i].Expr, stmt.GroupBy) {
			return cerrors.New(cerrors.InvalidArgument,
				"SELECT expression is not part of GROUP BY or an aggregate")
		}
	}

	return nil
}

func validateNoMixedAggregates(stmt *Statement) error {
	if !stmt.HasAggregates() {
		return nil
	}

	for i := range stmt.Proj.Fields {
		if hasUnaggregatedPath(stmt.Proj.Fields[i].Expr) {
			return cerrors.New(cerrors.InvalidArgument,
				"SELECT cannot mix aggregates and non-aggregated fields without GROUP BY")
		}
	}

	return nil
}

// strip removes the FROM alias head from a path (alias.a → a). A lone alias
// (the whole document) becomes an empty path.
func (p *parser) strip(segs []string) []string {
	if len(segs) > 0 && segs[0] == p.alias {
		return segs[1:]
	}

	return segs
}
