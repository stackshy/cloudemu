package cosmossql

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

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
	case *AggregateExpr, *LiteralExpr, *ExistsExpr:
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

// toLegacyExpr bridges classic Cosmos predicates onto the shared expr AST so
// existing callers inspecting Statement.Where keep working. It returns nil
// whenever e uses a construct outside expr's model.
func toLegacyExpr(e Expr, fromAlias string) expr.Node {
	if e == nil {
		return nil
	}

	switch n := e.(type) {
	case *BinaryExpr:
		return legacyBinary(n, fromAlias)
	case *UnaryExpr:
		if n.Op != opNot {
			return nil
		}

		child := toLegacyExpr(n.Operand, fromAlias)
		if child == nil {
			return nil
		}

		return guardedNot(child)
	case *BetweenExpr:
		return legacyBetween(n, fromAlias)
	case *InExpr:
		return legacyIn(n, fromAlias)
	case *FuncCallExpr:
		return legacyBoolFunc(n, fromAlias)
	default:
		return nil
	}
}

func legacyBinary(n *BinaryExpr, fromAlias string) expr.Node {
	switch n.Op {
	case opAnd, opOr:
		l := toLegacyExpr(n.Left, fromAlias)
		r := toLegacyExpr(n.Right, fromAlias)

		if l == nil || r == nil {
			return nil
		}

		if n.Op == opAnd {
			return &expr.And{Left: l, Right: r}
		}

		return &expr.Or{Left: l, Right: r}
	case "=", opNotEqual, "<", opLessEq, ">", opGreaterEq:
		lo := toLegacyOperand(n.Left, fromAlias)
		ro := toLegacyOperand(n.Right, fromAlias)

		if lo == nil || ro == nil {
			return nil
		}

		return &expr.Comparison{Op: n.Op, Left: lo, Right: ro}
	default:
		return nil
	}
}

func legacyBetween(n *BetweenExpr, fromAlias string) expr.Node {
	if n.Not {
		return nil
	}

	v := toLegacyOperand(n.Expr, fromAlias)
	lo := toLegacyOperand(n.Lo, fromAlias)
	hi := toLegacyOperand(n.Hi, fromAlias)

	if v == nil || lo == nil || hi == nil {
		return nil
	}

	return &expr.Between{Operand: v, Lo: lo, Hi: hi}
}

func legacyIn(n *InExpr, fromAlias string) expr.Node {
	if n.Not {
		return nil
	}

	v := toLegacyOperand(n.Expr, fromAlias)
	if v == nil {
		return nil
	}

	list := make([]expr.Operand, 0, len(n.List))

	for _, it := range n.List {
		op := toLegacyOperand(it, fromAlias)
		if op == nil {
			return nil
		}

		list = append(list, op)
	}

	return &expr.In{Operand: v, List: list}
}

func legacyBoolFunc(n *FuncCallExpr, fromAlias string) expr.Node {
	name := strings.ToUpper(n.Name)

	if name == fnIsDefined || name == fnIsNull {
		return legacyUnaryBoolFunc(name, n.Args, fromAlias)
	}

	if len(n.Args) != pairArgs {
		return nil
	}

	p := toLegacyPath(n.Args[0], fromAlias)
	arg := toLegacyOperand(n.Args[1], fromAlias)

	if p == nil || arg == nil {
		return nil
	}

	switch name {
	case fnStartsWith:
		return &expr.BeginsWith{Path: p, Prefix: arg}
	case fnContains:
		return &expr.Contains{Path: p, Operand: arg}
	case fnArrayContains:
		return &expr.And{Left: isArray(p), Right: &expr.Contains{Path: p, Operand: arg}}
	default:
		return nil
	}
}

func legacyUnaryBoolFunc(name string, args []Expr, fromAlias string) expr.Node {
	if len(args) != 1 {
		return nil
	}

	p := toLegacyPath(args[0], fromAlias)
	if p == nil {
		return nil
	}

	if name == fnIsDefined {
		return &expr.AttrExists{Path: p}
	}

	return &expr.Comparison{Op: "=", Left: p, Right: &expr.ValueOperand{Value: nil}}
}

func toLegacyOperand(e Expr, fromAlias string) expr.Operand {
	switch n := e.(type) {
	case *LiteralExpr:
		return &expr.ValueOperand{Value: n.Value}
	case *UnaryExpr:
		if n.Op == "-" {
			if lit, ok := n.Operand.(*LiteralExpr); ok {
				if f, isNum := lit.Value.(float64); isNum {
					return &expr.ValueOperand{Value: -f}
				}
			}
		}

		return nil
	case *PathExpr:
		return toLegacyPath(n, fromAlias)
	default:
		return nil
	}
}

func toLegacyPath(e Expr, fromAlias string) *expr.PathOperand {
	pe, ok := e.(*PathExpr)
	if !ok {
		return nil
	}

	parts := make([]expr.PathPart, len(pe.Parts))
	for i, p := range pe.Parts {
		parts[i] = expr.PathPart{Name: p.Name, Index: p.Index, IsIndex: p.IsIndex}
	}

	if len(parts) > 0 && !parts[0].IsIndex && parts[0].Name == fromAlias {
		parts = parts[1:]
	}

	return &expr.PathOperand{Parts: parts}
}

// guardedNot negates child using Cosmos three-valued logic for single-field
// predicates. NOT IS_DEFINED is left unguarded so it still matches absent
// fields.
func guardedNot(child expr.Node) expr.Node {
	path := negationPath(child)
	if path == nil {
		return &expr.Not{Child: child}
	}

	return &expr.And{Left: &expr.AttrExists{Path: path}, Right: &expr.Not{Child: child}}
}

func negationPath(n expr.Node) *expr.PathOperand {
	switch t := n.(type) {
	case *expr.Comparison:
		return pathOrNil(t.Left)
	case *expr.BeginsWith:
		return t.Path
	case *expr.Contains:
		return t.Path
	case *expr.Between:
		return pathOrNil(t.Operand)
	case *expr.In:
		return pathOrNil(t.Operand)
	case *expr.And:
		return arrayGatePath(t)
	default:
		return nil
	}
}

func pathOrNil(o expr.Operand) *expr.PathOperand {
	if p, ok := o.(*expr.PathOperand); ok {
		return p
	}

	return nil
}

func arrayGatePath(a *expr.And) *expr.PathOperand {
	if _, ok := a.Left.(*expr.AttrType); !ok {
		return nil
	}

	if c, ok := a.Right.(*expr.Contains); ok {
		return c.Path
	}

	return nil
}

func isArray(path *expr.PathOperand) expr.Node {
	return &expr.AttrType{Path: path, Type: &expr.ValueOperand{Value: "L"}}
}
