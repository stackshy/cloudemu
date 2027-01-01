package cosmossql

// Expr is a Cosmos SQL expression AST node.
type Expr interface {
	isCosmosExpr()
}

// LiteralExpr is a string, float64, bool, nil, or parameter-resolved value.
type LiteralExpr struct {
	Value any
}

// PathStep is one step in a PathExpr: a named field or an integer index.
type PathStep struct {
	Name    string
	Index   int
	IsIndex bool
}

// PathExpr is an unstripped dotted/bracketed property path (e.g. c.tags[0]).
type PathExpr struct {
	Parts []PathStep
}

// UnaryExpr applies unary "-", "+", or "NOT".
type UnaryExpr struct {
	Op      string
	Operand Expr
}

// BinaryExpr applies a binary logical, relational, or arithmetic operator.
type BinaryExpr struct {
	Op    string
	Left  Expr
	Right Expr
}

// LikeExpr represents expr [NOT] LIKE pattern [ESCAPE escape].
type LikeExpr struct {
	Expr    Expr
	Pattern Expr
	Escape  Expr
	Not     bool
}

// BetweenExpr represents expr [NOT] BETWEEN lo AND hi.
type BetweenExpr struct {
	Expr Expr
	Lo   Expr
	Hi   Expr
	Not  bool
}

// InExpr represents expr [NOT] IN (list...).
type InExpr struct {
	Expr Expr
	List []Expr
	Not  bool
}

// ArrayLiteralExpr is [item1, item2, ...].
type ArrayLiteralExpr struct {
	Items []Expr
}

// ObjectField is one key:value pair of an ObjectLiteralExpr.
type ObjectField struct {
	Key   string
	Value Expr
}

// ObjectLiteralExpr is {'k': v, ...}.
type ObjectLiteralExpr struct {
	Fields []ObjectField
}

// FuncCallExpr is a built-in scalar or boolean SQL function call.
type FuncCallExpr struct {
	Name string
	Args []Expr
}

// AggregateExpr is COUNT/SUM/AVG/MIN/MAX. Star is true for COUNT(*) / COUNT(1).
type AggregateExpr struct {
	Func string
	Arg  Expr
	Star bool
}

// ExistsExpr is EXISTS(subquery).
type ExistsExpr struct {
	Subquery *Statement
}

func (*LiteralExpr) isCosmosExpr()       {}
func (*PathExpr) isCosmosExpr()          {}
func (*UnaryExpr) isCosmosExpr()         {}
func (*BinaryExpr) isCosmosExpr()        {}
func (*LikeExpr) isCosmosExpr()          {}
func (*BetweenExpr) isCosmosExpr()       {}
func (*InExpr) isCosmosExpr()            {}
func (*ArrayLiteralExpr) isCosmosExpr()  {}
func (*ObjectLiteralExpr) isCosmosExpr() {}
func (*FuncCallExpr) isCosmosExpr()      {}
func (*AggregateExpr) isCosmosExpr()     {}
func (*ExistsExpr) isCosmosExpr()        {}

func containsAggregate(e Expr) bool {
	if e == nil {
		return false
	}

	switch n := e.(type) {
	case *AggregateExpr:
		return true
	case *UnaryExpr:
		return containsAggregate(n.Operand)
	case *BinaryExpr:
		return containsAggregate(n.Left) || containsAggregate(n.Right)
	case *ArrayLiteralExpr:
		return anyAggregate(n.Items)
	case *ObjectLiteralExpr:
		return objectHasAggregate(n.Fields)
	case *FuncCallExpr:
		return anyAggregate(n.Args)
	default:
		return false
	}
}

func objectHasAggregate(fields []ObjectField) bool {
	for i := range fields {
		if containsAggregate(fields[i].Value) {
			return true
		}
	}

	return false
}

func anyAggregate(items []Expr) bool {
	for _, it := range items {
		if containsAggregate(it) {
			return true
		}
	}

	return false
}

func simplePath(e Expr) []string {
	pe, ok := e.(*PathExpr)
	if !ok {
		return nil
	}

	out := make([]string, len(pe.Parts))

	for i, part := range pe.Parts {
		if part.IsIndex {
			return nil
		}

		out[i] = part.Name
	}

	return out
}

func simpleAggregate(e Expr) (*Aggregate, bool) {
	ae, ok := e.(*AggregateExpr)
	if !ok {
		return nil, false
	}

	if ae.Star {
		return &Aggregate{Func: ae.Func}, true
	}

	path := simplePath(ae.Arg)
	if path == nil {
		return nil, false
	}

	return &Aggregate{Func: ae.Func, Path: path}, true
}

func hasUnaggregatedPath(e Expr) bool {
	if e == nil {
		return false
	}

	switch n := e.(type) {
	case *AggregateExpr, *LiteralExpr, *ExistsExpr:
		return false
	case *PathExpr:
		return true
	case *UnaryExpr:
		return hasUnaggregatedPath(n.Operand)
	case *BinaryExpr:
		return hasUnaggregatedPath(n.Left) || hasUnaggregatedPath(n.Right)
	case *ArrayLiteralExpr:
		return anyUnaggregatedPath(n.Items)
	case *ObjectLiteralExpr:
		return objectHasUnaggregatedPath(n.Fields)
	case *FuncCallExpr:
		return anyUnaggregatedPath(n.Args)
	default:
		return false
	}
}

func objectHasUnaggregatedPath(fields []ObjectField) bool {
	for i := range fields {
		if hasUnaggregatedPath(fields[i].Value) {
			return true
		}
	}

	return false
}

func anyUnaggregatedPath(items []Expr) bool {
	for _, it := range items {
		if hasUnaggregatedPath(it) {
			return true
		}
	}

	return false
}

func exprEqual(a, b Expr) bool {
	if a == nil || b == nil {
		return a == b
	}

	switch x := a.(type) {
	case *LiteralExpr:
		y, ok := b.(*LiteralExpr)
		return ok && valuesEqual(x.Value, y.Value)
	case *PathExpr:
		y, ok := b.(*PathExpr)
		return ok && pathStepsEqual(x.Parts, y.Parts)
	default:
		return compoundExprEqual(a, b)
	}
}

func compoundExprEqual(a, b Expr) bool {
	switch x := a.(type) {
	case *UnaryExpr:
		y, ok := b.(*UnaryExpr)
		return ok && x.Op == y.Op && exprEqual(x.Operand, y.Operand)
	case *BinaryExpr:
		y, ok := b.(*BinaryExpr)
		return ok && x.Op == y.Op && exprEqual(x.Left, y.Left) && exprEqual(x.Right, y.Right)
	default:
		return callExprEqual(a, b)
	}
}

func callExprEqual(a, b Expr) bool {
	switch x := a.(type) {
	case *AggregateExpr:
		y, ok := b.(*AggregateExpr)
		return ok && x.Func == y.Func && x.Star == y.Star && exprEqual(x.Arg, y.Arg)
	case *FuncCallExpr:
		y, ok := b.(*FuncCallExpr)
		return ok && x.Name == y.Name && exprSlicesEqual(x.Args, y.Args)
	default:
		return literalCompoundEqual(a, b)
	}
}

func literalCompoundEqual(a, b Expr) bool {
	switch x := a.(type) {
	case *ArrayLiteralExpr:
		y, ok := b.(*ArrayLiteralExpr)
		return ok && exprSlicesEqual(x.Items, y.Items)
	case *ObjectLiteralExpr:
		y, ok := b.(*ObjectLiteralExpr)
		return ok && objectFieldsEqual(x.Fields, y.Fields)
	default:
		return false
	}
}

func objectFieldsEqual(a, b []ObjectField) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i].Key != b[i].Key || !exprEqual(a[i].Value, b[i].Value) {
			return false
		}
	}

	return true
}

func isValidGroupedExpr(e Expr, groupBy []Expr) bool {
	if e == nil {
		return true
	}

	for _, ge := range groupBy {
		if exprEqual(e, ge) {
			return true
		}
	}

	switch n := e.(type) {
	case *AggregateExpr, *LiteralExpr:
		return true
	case *PathExpr:
		return false
	case *UnaryExpr:
		return isValidGroupedExpr(n.Operand, groupBy)
	case *BinaryExpr:
		return isValidGroupedExpr(n.Left, groupBy) && isValidGroupedExpr(n.Right, groupBy)
	default:
		return isValidGroupedCompound(e, groupBy)
	}
}

func isValidGroupedCompound(e Expr, groupBy []Expr) bool {
	switch n := e.(type) {
	case *ArrayLiteralExpr:
		return allValidGrouped(n.Items, groupBy)
	case *ObjectLiteralExpr:
		for i := range n.Fields {
			if !isValidGroupedExpr(n.Fields[i].Value, groupBy) {
				return false
			}
		}

		return true
	case *FuncCallExpr:
		return allValidGrouped(n.Args, groupBy)
	default:
		return false
	}
}

func allValidGrouped(items, groupBy []Expr) bool {
	for _, it := range items {
		if !isValidGroupedExpr(it, groupBy) {
			return false
		}
	}

	return true
}

func pathStepsEqual(a, b []PathStep) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func exprSlicesEqual(a, b []Expr) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if !exprEqual(a[i], b[i]) {
			return false
		}
	}

	return true
}
