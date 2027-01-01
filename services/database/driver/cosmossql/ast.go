// Package cosmossql parses and evaluates Cosmos DB SQL queries.
package cosmossql

// ProjKind is the shape of a SELECT projection.
type ProjKind int

const (
	// ProjStar is SELECT *: the whole document.
	ProjStar ProjKind = iota
	// ProjFields is SELECT c.a, c.b AS x: an object of the named fields.
	ProjFields
	// ProjValue is SELECT VALUE <expr>: the bare value of one expression per row.
	ProjValue
	// ProjAggregate is SELECT VALUE COUNT(1) / SUM(c.x): a single scalar over
	// the whole result set.
	ProjAggregate
)

// FromClause describes the FROM binding of a statement. When InExpr is set
// (e.g. FROM t IN c.tags inside EXISTS), Alias iterates over elements of InExpr.
type FromClause struct {
	Alias  string
	InExpr Expr
}

// JoinClause describes a JOIN alias IN <expr> clause.
type JoinClause struct {
	Alias  string
	InExpr Expr
}

// Statement is a parsed Cosmos SQL query.
type Statement struct {
	Distinct  bool
	Top       int // 0 = no TOP
	Proj      Projection
	From      FromClause
	Joins     []JoinClause
	WhereExpr Expr // nil = match all
	GroupBy   []Expr
	OrderBy   []OrderTerm
	Offset    int
	Limit     int // -1 = no LIMIT
}

// Projection describes what SELECT returns.
type Projection struct {
	Kind      ProjKind
	Fields    []ProjField // ProjFields
	ValuePath []string    // ProjValue when ValueExpr is a simple path
	ValueExpr Expr        // ProjValue
	Aggregate *Aggregate  // ProjAggregate
	// Bare reports a projection written without SELECT VALUE. For an aggregate
	// this wraps the scalar in {"$1": v}; ignored otherwise.
	Bare bool
}

// ProjField is one item of a field projection: an expression (and its simple
// path when applicable) plus its output alias.
type ProjField struct {
	Path  []string
	Expr  Expr
	Alias string
}

// Aggregate is a COUNT/SUM/AVG/MIN/MAX over the matched documents. Path is nil
// for COUNT(1)/COUNT(*).
type Aggregate struct {
	Func string
	Path []string
}

// OrderTerm is one ORDER BY key.
type OrderTerm struct {
	Path []string
	Expr Expr
	Desc bool
}

// HasAggregates reports whether the projection computes any aggregate function.
func (s *Statement) HasAggregates() bool {
	if s.Proj.Kind == ProjAggregate {
		return true
	}

	if s.Proj.Kind == ProjValue {
		return containsAggregate(s.Proj.ValueExpr)
	}

	if s.Proj.Kind == ProjFields {
		for i := range s.Proj.Fields {
			if containsAggregate(s.Proj.Fields[i].Expr) {
				return true
			}
		}
	}

	return false
}

// PagesByDocument reports whether the rows of a query follow the container's
// document order one by one, so that a page can start after a document.
func (s *Statement) PagesByDocument() bool {
	return s.From.InExpr == nil && len(s.Joins) == 0 && len(s.GroupBy) == 0 && len(s.OrderBy) == 0 &&
		!s.Distinct && s.Top == 0 && s.Offset == 0 && s.Limit < 0 && !s.HasAggregates()
}
