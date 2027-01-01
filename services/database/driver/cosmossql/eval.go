package cosmossql

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

type rowEnv map[string]any

type evalResult struct {
	val     any
	defined bool
}

func undefResult() evalResult { return evalResult{} }

func def(v any) evalResult { return evalResult{val: v, defined: true} }

// Eval runs the full Cosmos SQL query (JOIN, WHERE, GROUP BY, aggregates,
// ORDER BY, projection, DISTINCT, TOP/OFFSET/LIMIT) over items.
func (s *Statement) Eval(items []map[string]any) ([]any, error) {
	envs, err := s.initialEnvs(items)
	if err != nil {
		return nil, err
	}

	return s.evalEnvs(envs)
}

func (s *Statement) initialEnvs(items []map[string]any) ([]rowEnv, error) {
	if s.From.InExpr == nil {
		envs := make([]rowEnv, 0, len(items))
		for _, it := range items {
			envs = append(envs, rowEnv{s.From.Alias: it})
		}

		return envs, nil
	}

	root := rootAlias(s.From.InExpr)
	envs := make([]rowEnv, 0, len(items))

	for _, it := range items {
		base := rowEnv{}
		if root != "" {
			base[root] = it
		}

		res, err := s.evalExpr(s.From.InExpr, base)
		if err != nil {
			return nil, err
		}

		arr, ok := res.val.([]any)
		if !res.defined || !ok {
			continue
		}

		for _, elem := range arr {
			envs = append(envs, rowEnv{s.From.Alias: elem})
		}
	}

	return envs, nil
}

func rootAlias(e Expr) string {
	pe, ok := e.(*PathExpr)
	if !ok || len(pe.Parts) == 0 || pe.Parts[0].IsIndex {
		return ""
	}

	return pe.Parts[0].Name
}

// EvalWhere reports whether a single document matches the query's JOIN and
// WHERE clauses. It is used by patch precondition checks.
func (s *Statement) EvalWhere(item map[string]any) (bool, error) {
	if s.WhereExpr == nil && len(s.Joins) == 0 {
		return true, nil
	}

	envs, err := s.expandJoins([]rowEnv{{s.From.Alias: item}})
	if err != nil {
		return false, err
	}

	for _, env := range envs {
		ok, err := s.evalBool(s.WhereExpr, env)
		if err != nil {
			return false, err
		}

		if ok {
			return true, nil
		}
	}

	return false, nil
}

func (s *Statement) evalEnvs(envs []rowEnv) ([]any, error) {
	expanded, err := s.expandJoins(envs)
	if err != nil {
		return nil, err
	}

	matched, err := s.filterEnvs(expanded)
	if err != nil {
		return nil, err
	}

	var rows []any

	switch {
	case len(s.GroupBy) > 0:
		rows, err = s.evalGrouped(matched)
	case s.HasAggregates():
		rows, err = s.evalUngroupedAggregates(matched)
	default:
		rows, err = s.evalRows(matched)
	}

	if err != nil {
		return nil, err
	}

	if s.Distinct {
		rows = distinctRows(rows)
	}

	return sqlPage(rows, s), nil
}

func (s *Statement) expandJoins(envs []rowEnv) ([]rowEnv, error) {
	cur := envs

	for _, j := range s.Joins {
		var next []rowEnv

		for _, env := range cur {
			res, err := s.evalExpr(j.InExpr, env)
			if err != nil {
				return nil, err
			}

			arr, ok := res.val.([]any)
			if !res.defined || !ok {
				continue
			}

			for _, elem := range arr {
				child := cloneEnv(env)
				child[j.Alias] = elem
				next = append(next, child)
			}
		}

		cur = next
	}

	return cur, nil
}

func (s *Statement) filterEnvs(envs []rowEnv) ([]rowEnv, error) {
	if s.WhereExpr == nil {
		return envs, nil
	}

	out := make([]rowEnv, 0, len(envs))

	for _, env := range envs {
		ok, err := s.evalBool(s.WhereExpr, env)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, env)
		}
	}

	return out, nil
}

func (s *Statement) evalRows(matched []rowEnv) ([]any, error) {
	if len(s.OrderBy) > 0 {
		if err := s.sortEnvs(matched); err != nil {
			return nil, err
		}
	}

	out := make([]any, 0, len(matched))

	for _, env := range matched {
		res, ok, err := s.projectEnv(env)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, res)
		}
	}

	return out, nil
}

func (s *Statement) projectEnv(env rowEnv) (val any, ok bool, err error) {
	//nolint:exhaustive // ProjAggregate is routed through evalUngroupedAggregates.
	switch s.Proj.Kind {
	case ProjStar:
		return env[s.From.Alias], true, nil
	case ProjValue:
		res, err := s.evalExpr(s.Proj.ValueExpr, env)
		if err != nil {
			return nil, false, err
		}

		return res.val, res.defined, nil
	case ProjFields:
		obj := map[string]any{}
		unnamed := 0

		for i := range s.Proj.Fields {
			f := &s.Proj.Fields[i]

			res, err := s.evalExpr(f.Expr, env)
			if err != nil {
				return nil, false, err
			}

			key := fieldKey(f, &unnamed)

			if res.defined {
				obj[key] = res.val
			}
		}

		return obj, true, nil
	default:
		return nil, false, nil
	}
}

type rowGroup struct {
	keys []evalResult
	rows []rowEnv
}

func (s *Statement) evalGrouped(matched []rowEnv) ([]any, error) {
	groups, err := s.buildGroups(matched)
	if err != nil {
		return nil, err
	}

	if len(s.OrderBy) > 0 {
		if err := s.sortGroups(groups); err != nil {
			return nil, err
		}
	}

	out := make([]any, 0, len(groups))

	for _, g := range groups {
		row, ok, err := s.projectGroup(g)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, row)
		}
	}

	return out, nil
}

func (s *Statement) buildGroups(matched []rowEnv) ([]*rowGroup, error) {
	groups := make([]*rowGroup, 0)
	index := make(map[string]*rowGroup)

	for _, env := range matched {
		keys, k, err := s.groupKeyFor(env)
		if err != nil {
			return nil, err
		}

		g, ok := index[k]
		if !ok {
			g = &rowGroup{keys: keys}
			index[k] = g
			groups = append(groups, g)
		}

		g.rows = append(g.rows, env)
	}

	return groups, nil
}

func (s *Statement) groupKeyFor(env rowEnv) (keys []evalResult, encoded string, err error) {
	keys = make([]evalResult, len(s.GroupBy))

	var kb strings.Builder

	for i, ge := range s.GroupBy {
		res, eerr := s.evalExpr(ge, env)
		if eerr != nil {
			return nil, "", eerr
		}

		keys[i] = res

		if i > 0 {
			kb.WriteByte('\x1f')
		}

		kb.WriteString(canonicalResultKey(res))
	}

	return keys, kb.String(), nil
}

func (s *Statement) evalUngroupedAggregates(matched []rowEnv) ([]any, error) {
	if s.Proj.Kind == ProjAggregate {
		return s.evalSingleAggregate(matched)
	}

	g := &rowGroup{rows: matched}

	row, ok, err := s.projectGroup(g)
	if err != nil || !ok {
		return []any{}, err
	}

	if s.Proj.Kind == ProjFields {
		if obj, isObj := row.(map[string]any); isObj && len(obj) == 0 {
			return []any{}, nil
		}
	}

	return []any{row}, nil
}

func (s *Statement) evalSingleAggregate(matched []rowEnv) ([]any, error) {
	ae := s.singleAggregateExpr()

	res, err := s.evalAggregate(ae, matched)
	if err != nil || !res.defined {
		return []any{}, err
	}

	if s.Proj.Bare {
		return []any{map[string]any{"$1": res.val}}, nil
	}

	return []any{res.val}, nil
}

func (s *Statement) singleAggregateExpr() *AggregateExpr {
	if orig, ok := s.Proj.ValueExpr.(*AggregateExpr); ok {
		return orig
	}

	ae := &AggregateExpr{Func: s.Proj.Aggregate.Func, Star: len(s.Proj.Aggregate.Path) == 0}
	if len(s.Proj.Aggregate.Path) == 0 {
		return ae
	}

	steps := make([]PathStep, 0, len(s.Proj.Aggregate.Path)+1)
	steps = append(steps, PathStep{Name: s.From.Alias})

	for _, seg := range s.Proj.Aggregate.Path {
		steps = append(steps, PathStep{Name: seg})
	}

	ae.Arg = &PathExpr{Parts: steps}

	return ae
}

func (s *Statement) projectGroup(g *rowGroup) (val any, ok bool, err error) {
	if s.Proj.Kind == ProjValue {
		res, err := s.evalGroupExpr(s.Proj.ValueExpr, g)
		if err != nil {
			return nil, false, err
		}

		return res.val, res.defined, nil
	}

	obj := map[string]any{}
	unnamed := 0

	for i := range s.Proj.Fields {
		f := &s.Proj.Fields[i]

		res, err := s.evalGroupExpr(f.Expr, g)
		if err != nil {
			return nil, false, err
		}

		key := fieldKey(f, &unnamed)

		if res.defined {
			obj[key] = res.val
		}
	}

	return obj, true, nil
}

func (s *Statement) evalGroupExpr(e Expr, g *rowGroup) (evalResult, error) {
	for i, ge := range s.GroupBy {
		if exprEqual(e, ge) {
			return g.keys[i], nil
		}
	}

	switch n := e.(type) {
	case *AggregateExpr:
		return s.evalAggregate(n, g.rows)
	case *LiteralExpr:
		return def(n.Value), nil
	case *UnaryExpr:
		return s.evalGroupUnary(n, g)
	case *BinaryExpr:
		return s.evalGroupBinary(n, g)
	case *FuncCallExpr:
		return s.evalGroupFunc(n, g)
	case *ObjectLiteralExpr:
		return s.evalGroupObject(n, g)
	case *ArrayLiteralExpr:
		return s.evalGroupArray(n, g)
	default:
		return undefResult(), nil
	}
}

func (s *Statement) evalGroupUnary(n *UnaryExpr, g *rowGroup) (evalResult, error) {
	op, err := s.evalGroupExpr(n.Operand, g)
	if err != nil {
		return undefResult(), err
	}

	return applyUnary(n.Op, op), nil
}

func (s *Statement) evalGroupBinary(n *BinaryExpr, g *rowGroup) (evalResult, error) {
	l, err := s.evalGroupExpr(n.Left, g)
	if err != nil {
		return undefResult(), err
	}

	r, err := s.evalGroupExpr(n.Right, g)
	if err != nil {
		return undefResult(), err
	}

	return applyBinary(n.Op, l, r), nil
}

func (s *Statement) evalGroupFunc(n *FuncCallExpr, g *rowGroup) (evalResult, error) {
	args := make([]evalResult, len(n.Args))

	for i, a := range n.Args {
		res, err := s.evalGroupExpr(a, g)
		if err != nil {
			return undefResult(), err
		}

		args[i] = res
	}

	return applyFunc(n.Name, args), nil
}

func (s *Statement) evalGroupObject(n *ObjectLiteralExpr, g *rowGroup) (evalResult, error) {
	obj := make(map[string]any, len(n.Fields))

	for _, f := range n.Fields {
		res, err := s.evalGroupExpr(f.Value, g)
		if err != nil {
			return undefResult(), err
		}

		if res.defined {
			obj[f.Key] = res.val
		}
	}

	return def(obj), nil
}

func (s *Statement) evalGroupArray(n *ArrayLiteralExpr, g *rowGroup) (evalResult, error) {
	arr := make([]any, 0, len(n.Items))

	for _, it := range n.Items {
		res, err := s.evalGroupExpr(it, g)
		if err != nil {
			return undefResult(), err
		}

		if res.defined {
			arr = append(arr, res.val)
		}
	}

	return def(arr), nil
}

func (s *Statement) evalAggregate(ae *AggregateExpr, rows []rowEnv) (evalResult, error) {
	if ae.Func == aggCount {
		if ae.Star {
			return def(float64(len(rows))), nil
		}

		n := 0

		for _, env := range rows {
			res, err := s.evalExpr(ae.Arg, env)
			if err != nil {
				return undefResult(), err
			}

			if res.defined {
				n++
			}
		}

		return def(float64(n)), nil
	}

	vals := make([]any, 0, len(rows))

	for _, env := range rows {
		res, err := s.evalExpr(ae.Arg, env)
		if err != nil {
			return undefResult(), err
		}

		if res.defined {
			vals = append(vals, res.val)
		}
	}

	return reduceAggregate(ae.Func, vals), nil
}

func reduceAggregate(fn string, vals []any) evalResult {
	if fn == aggSum || fn == aggAvg {
		return reduceSumAvg(fn, vals)
	}

	return reduceMinMax(fn, vals)
}

func reduceSumAvg(fn string, vals []any) evalResult {
	if len(vals) == 0 {
		return undefResult()
	}

	sum := 0.0

	for _, v := range vals {
		f, ok := toFloat(v)
		if !ok {
			return undefResult()
		}

		sum += f
	}

	if fn == aggAvg {
		return def(sum / float64(len(vals)))
	}

	return def(sum)
}

func reduceMinMax(fn string, vals []any) evalResult {
	var best any

	hasBest := false

	for _, v := range vals {
		if !isComparableScalar(v) {
			return undefResult()
		}

		if !hasBest {
			best = v
			hasBest = true

			continue
		}

		c := compareScalars(v, best)
		if (fn == aggMin && c < 0) || (fn == aggMax && c > 0) {
			best = v
		}
	}

	if !hasBest {
		return undefResult()
	}

	return def(best)
}

func isComparableScalar(v any) bool {
	switch v.(type) {
	case nil, bool, float64, int, int64, string:
		return true
	default:
		return false
	}
}

// compareScalars orders Cosmos scalars by the documented precedence
// null < bool < number < string, independent of input order.
func compareScalars(a, b any) int {
	ra, rb := typeRank(a), typeRank(b)
	if ra != rb {
		return cmp.Compare(ra, rb)
	}

	c, _ := orderedCompare(a, b)

	return c
}

func (s *Statement) evalBool(e Expr, env rowEnv) (bool, error) {
	if e == nil {
		return true, nil
	}

	res, err := s.evalExpr(e, env)
	if err != nil {
		return false, err
	}

	b, ok := res.val.(bool)

	return res.defined && ok && b, nil
}

func (s *Statement) evalExpr(e Expr, env rowEnv) (evalResult, error) {
	switch n := e.(type) {
	case *LiteralExpr:
		return def(n.Value), nil
	case *PathExpr:
		return evalPath(n, env), nil
	case *UnaryExpr:
		op, err := s.evalExpr(n.Operand, env)
		if err != nil {
			return undefResult(), err
		}

		return applyUnary(n.Op, op), nil
	case *BinaryExpr:
		return s.evalBinary(n, env)
	default:
		return s.evalCompoundExpr(e, env)
	}
}

func (s *Statement) evalCompoundExpr(e Expr, env rowEnv) (evalResult, error) {
	switch n := e.(type) {
	case *LikeExpr:
		return s.evalLike(n, env)
	case *BetweenExpr:
		return s.evalBetween(n, env)
	case *InExpr:
		return s.evalIn(n, env)
	case *ArrayLiteralExpr:
		return s.evalArrayLiteral(n, env)
	case *ObjectLiteralExpr:
		return s.evalObjectLiteral(n, env)
	case *FuncCallExpr:
		return s.evalFuncCall(n, env)
	case *ExistsExpr:
		return s.evalExists(n, env)
	default:
		return undefResult(), cerrors.New(cerrors.InvalidArgument, "unsupported expression node")
	}
}

func (s *Statement) evalBinary(n *BinaryExpr, env rowEnv) (evalResult, error) {
	if n.Op == opAnd {
		return s.evalLogicAnd(n, env)
	}

	if n.Op == opOr {
		return s.evalLogicOr(n, env)
	}

	l, err := s.evalExpr(n.Left, env)
	if err != nil {
		return undefResult(), err
	}

	r, err := s.evalExpr(n.Right, env)
	if err != nil {
		return undefResult(), err
	}

	return applyBinary(n.Op, l, r), nil
}

func asBool(r evalResult) (val, ok bool) {
	if !r.defined {
		return false, false
	}

	b, isBool := r.val.(bool)

	return b, isBool
}

func (s *Statement) evalLogicAnd(n *BinaryExpr, env rowEnv) (evalResult, error) {
	l, err := s.evalExpr(n.Left, env)
	if err != nil {
		return undefResult(), err
	}

	lb, lok := asBool(l)
	if lok && !lb {
		return def(false), nil
	}

	r, err := s.evalExpr(n.Right, env)
	if err != nil {
		return undefResult(), err
	}

	rb, rok := asBool(r)
	if rok && !rb {
		return def(false), nil
	}

	if lok && rok {
		return def(true), nil
	}

	return undefResult(), nil
}

func (s *Statement) evalLogicOr(n *BinaryExpr, env rowEnv) (evalResult, error) {
	l, err := s.evalExpr(n.Left, env)
	if err != nil {
		return undefResult(), err
	}

	lb, lok := asBool(l)
	if lok && lb {
		return def(true), nil
	}

	r, err := s.evalExpr(n.Right, env)
	if err != nil {
		return undefResult(), err
	}

	rb, rok := asBool(r)
	if rok && rb {
		return def(true), nil
	}

	if lok && rok {
		return def(false), nil
	}

	return undefResult(), nil
}

func applyUnary(op string, x evalResult) evalResult {
	if !x.defined {
		return undefResult()
	}

	switch op {
	case opNot:
		b, ok := x.val.(bool)
		if !ok {
			return undefResult()
		}

		return def(!b)
	case "-":
		f, ok := toFloat(x.val)
		if !ok {
			return undefResult()
		}

		return def(-f)
	case "+":
		f, ok := toFloat(x.val)
		if !ok {
			return undefResult()
		}

		return def(f)
	default:
		return undefResult()
	}
}

func applyBinary(op string, l, r evalResult) evalResult {
	if !l.defined || !r.defined {
		return undefResult()
	}

	switch op {
	case "+", "-", "*", "/", "%":
		return applyArith(op, l.val, r.val)
	case "=":
		return def(valuesEqual(l.val, r.val))
	case opNotEqual:
		return def(!valuesEqual(l.val, r.val))
	case "<", opLessEq, ">", opGreaterEq:
		c, ok := orderedCompare(l.val, r.val)
		if !ok {
			return undefResult()
		}

		return def(cmpResult(op, c))
	default:
		return undefResult()
	}
}

func applyArith(op string, lv, rv any) evalResult {
	lf, lok := toFloat(lv)
	rf, rok := toFloat(rv)

	if !lok || !rok {
		return undefResult()
	}

	switch op {
	case "+":
		return def(lf + rf)
	case "-":
		return def(lf - rf)
	case "*":
		return def(lf * rf)
	case "/":
		if rf == 0 {
			return undefResult()
		}

		return def(lf / rf)
	case "%":
		if rf == 0 {
			return undefResult()
		}

		return def(math.Mod(lf, rf))
	default:
		return undefResult()
	}
}

func cmpResult(op string, c int) bool {
	switch op {
	case "<":
		return c < 0
	case opLessEq:
		return c <= 0
	case ">":
		return c > 0
	case opGreaterEq:
		return c >= 0
	default:
		return false
	}
}

func (s *Statement) evalLike(n *LikeExpr, env rowEnv) (evalResult, error) {
	ls, ps, ok, err := s.evalLikeOperands(n, env)
	if err != nil || !ok {
		return undefResult(), err
	}

	esc, hasEsc, err := s.evalLikeEscape(n.Escape, env)
	if err != nil {
		return undefResult(), err
	}

	hit, err := matchLike(ls, ps, esc, hasEsc)
	if err != nil {
		return undefResult(), err
	}

	return def(hit != n.Not), nil
}

func (s *Statement) evalLikeOperands(n *LikeExpr, env rowEnv) (str, pattern string, ok bool, err error) {
	lv, err := s.evalExpr(n.Expr, env)
	if err != nil {
		return "", "", false, err
	}

	pv, err := s.evalExpr(n.Pattern, env)
	if err != nil {
		return "", "", false, err
	}

	ls, lok := lv.val.(string)
	ps, pok := pv.val.(string)

	if !lv.defined || !pv.defined || !lok || !pok {
		return "", "", false, nil
	}

	return ls, ps, true, nil
}

func (s *Statement) evalLikeEscape(escExpr Expr, env rowEnv) (esc string, hasEsc bool, err error) {
	if escExpr == nil {
		return "", false, nil
	}

	ev, eerr := s.evalExpr(escExpr, env)
	if eerr != nil {
		return "", false, eerr
	}

	es, ok := ev.val.(string)
	if !ev.defined || !ok {
		return "", false, cerrors.New(cerrors.InvalidArgument, "ESCAPE character must be a single character string")
	}

	return es, true, nil
}

func (s *Statement) evalBetween(n *BetweenExpr, env rowEnv) (evalResult, error) {
	v, lo, hi, ok, err := s.evalBetweenOperands(n, env)
	if err != nil || !ok {
		return undefResult(), err
	}

	cLo, ok1 := orderedCompare(v.val, lo.val)
	cHi, ok2 := orderedCompare(v.val, hi.val)

	if !ok1 || !ok2 {
		return undefResult(), nil
	}

	inRange := cLo >= 0 && cHi <= 0

	return def(inRange != n.Not), nil
}

func (s *Statement) evalBetweenOperands(n *BetweenExpr, env rowEnv) (v, lo, hi evalResult, ok bool, err error) {
	v, err = s.evalExpr(n.Expr, env)
	if err != nil {
		return undefResult(), undefResult(), undefResult(), false, err
	}

	lo, err = s.evalExpr(n.Lo, env)
	if err != nil {
		return undefResult(), undefResult(), undefResult(), false, err
	}

	hi, err = s.evalExpr(n.Hi, env)
	if err != nil {
		return undefResult(), undefResult(), undefResult(), false, err
	}

	return v, lo, hi, v.defined && lo.defined && hi.defined, nil
}

func (s *Statement) evalIn(n *InExpr, env rowEnv) (evalResult, error) {
	v, err := s.evalExpr(n.Expr, env)
	if err != nil {
		return undefResult(), err
	}

	if !v.defined {
		return undefResult(), nil
	}

	found := false

	for _, item := range n.List {
		iv, ierr := s.evalExpr(item, env)
		if ierr != nil {
			return undefResult(), ierr
		}

		if iv.defined && valuesEqual(v.val, iv.val) {
			found = true
			break
		}
	}

	if n.Not {
		return def(!found), nil
	}

	return def(found), nil
}

func (s *Statement) evalArrayLiteral(n *ArrayLiteralExpr, env rowEnv) (evalResult, error) {
	arr := make([]any, 0, len(n.Items))

	for _, it := range n.Items {
		res, err := s.evalExpr(it, env)
		if err != nil {
			return undefResult(), err
		}

		if res.defined {
			arr = append(arr, res.val)
		}
	}

	return def(arr), nil
}

func (s *Statement) evalObjectLiteral(n *ObjectLiteralExpr, env rowEnv) (evalResult, error) {
	obj := make(map[string]any, len(n.Fields))

	for _, f := range n.Fields {
		res, err := s.evalExpr(f.Value, env)
		if err != nil {
			return undefResult(), err
		}

		if res.defined {
			obj[f.Key] = res.val
		}
	}

	return def(obj), nil
}

func (s *Statement) evalFuncCall(n *FuncCallExpr, env rowEnv) (evalResult, error) {
	args := make([]evalResult, len(n.Args))

	for i, a := range n.Args {
		res, err := s.evalExpr(a, env)
		if err != nil {
			return undefResult(), err
		}

		args[i] = res
	}

	return applyFunc(n.Name, args), nil
}

func applyFunc(name string, args []evalResult) evalResult {
	switch name {
	case fnIsDefined:
		return def(args[0].defined)
	case fnIsNull:
		return def(args[0].defined && args[0].val == nil)
	case fnArrayLength:
		return applyArrayLength(args[0])
	case fnConcat:
		return applyConcat(args)
	case fnStartsWith:
		return applyStringPair(args, strings.HasPrefix)
	case fnContains:
		return applyStringPair(args, strings.Contains)
	case fnArrayContains:
		return applyArrayContains(args)
	default:
		return undefResult()
	}
}

func applyArrayLength(arg evalResult) evalResult {
	if arr, ok := arg.val.([]any); arg.defined && ok {
		return def(float64(len(arr)))
	}

	return undefResult()
}

func applyConcat(args []evalResult) evalResult {
	var b strings.Builder

	for _, a := range args {
		s, ok := a.val.(string)
		if !a.defined || !ok {
			return undefResult()
		}

		b.WriteString(s)
	}

	return def(b.String())
}

func applyStringPair(args []evalResult, fn func(string, string) bool) evalResult {
	if !args[0].defined || !args[1].defined {
		return undefResult()
	}

	a, aok := args[0].val.(string)
	b, bok := args[1].val.(string)

	if !aok || !bok {
		return def(false)
	}

	return def(fn(a, b))
}

func applyArrayContains(args []evalResult) evalResult {
	if !args[0].defined || !args[1].defined {
		return undefResult()
	}

	arr, ok := args[0].val.([]any)
	if !ok {
		return def(false)
	}

	partial := len(args) == tripleArgs && isTrueBool(args[2])

	for _, elem := range arr {
		if elemMatches(elem, args[1].val, partial) {
			return def(true)
		}
	}

	return def(false)
}

func isTrueBool(r evalResult) bool {
	b, ok := asBool(r)
	return ok && b
}

func elemMatches(elem, target any, partial bool) bool {
	if partial {
		return partialMatch(elem, target)
	}

	return valuesEqual(elem, target)
}

func partialMatch(elem, target any) bool {
	tm, tok := target.(map[string]any)
	if !tok {
		return valuesEqual(elem, target)
	}

	em, eok := elem.(map[string]any)
	if !eok {
		return false
	}

	for k, tv := range tm {
		ev, exists := em[k]
		if !exists || !partialMatch(ev, tv) {
			return false
		}
	}

	return true
}

func (s *Statement) evalExists(n *ExistsExpr, env rowEnv) (evalResult, error) {
	sub := n.Subquery

	if sub.From.Alias == "" {
		rows, err := sub.evalEnvs([]rowEnv{cloneEnv(env)})
		if err != nil {
			return undefResult(), err
		}

		return def(len(rows) > 0), nil
	}

	if sub.From.InExpr == nil {
		return def(false), nil
	}

	res, err := s.evalExpr(sub.From.InExpr, env)
	if err != nil {
		return undefResult(), err
	}

	arr, ok := res.val.([]any)
	if !res.defined || !ok {
		return def(false), nil
	}

	envs := make([]rowEnv, 0, len(arr))

	for _, elem := range arr {
		child := cloneEnv(env)
		child[sub.From.Alias] = elem
		envs = append(envs, child)
	}

	rows, err := sub.evalEnvs(envs)
	if err != nil {
		return undefResult(), err
	}

	return def(len(rows) > 0), nil
}

func evalPath(p *PathExpr, env rowEnv) evalResult {
	if len(p.Parts) == 0 || p.Parts[0].IsIndex {
		return undefResult()
	}

	cur, ok := env[p.Parts[0].Name]
	if !ok {
		return undefResult()
	}

	for _, step := range p.Parts[1:] {
		cur, ok = stepPath(cur, step)
		if !ok {
			return undefResult()
		}
	}

	return def(cur)
}

func stepPath(cur any, step PathStep) (any, bool) {
	if step.IsIndex {
		arr, isArr := cur.([]any)
		if !isArr || step.Index < 0 || step.Index >= len(arr) {
			return nil, false
		}

		return arr[step.Index], true
	}

	m, isMap := cur.(map[string]any)
	if !isMap {
		return nil, false
	}

	next, exists := m[step.Name]

	return next, exists
}

func (s *Statement) sortEnvs(envs []rowEnv) error {
	keys := make([][]evalResult, len(envs))

	for i, env := range envs {
		rowKeys := make([]evalResult, len(s.OrderBy))

		for j, term := range s.OrderBy {
			res, err := s.evalExpr(term.Expr, env)
			if err != nil {
				return err
			}

			rowKeys[j] = res
		}

		keys[i] = rowKeys
	}

	sortWithKeys(envs, keys, s.OrderBy)

	return nil
}

func (s *Statement) sortGroups(groups []*rowGroup) error {
	keys := make([][]evalResult, len(groups))

	for i, g := range groups {
		rowKeys := make([]evalResult, len(s.OrderBy))

		for j, term := range s.OrderBy {
			res, err := s.evalGroupExpr(term.Expr, g)
			if err != nil {
				return err
			}

			rowKeys[j] = res
		}

		keys[i] = rowKeys
	}

	sortWithKeys(groups, keys, s.OrderBy)

	return nil
}

func sortWithKeys[T any](items []T, keys [][]evalResult, order []OrderTerm) {
	idx := make([]int, len(items))
	for i := range idx {
		idx[i] = i
	}

	sort.SliceStable(idx, func(a, b int) bool {
		ia, ib := idx[a], idx[b]

		for j, term := range order {
			c := compareResults(keys[ia][j], keys[ib][j])
			if term.Desc {
				c = -c
			}

			if c != 0 {
				return c < 0
			}
		}

		return false
	})

	sorted := make([]T, len(items))
	for i, k := range idx {
		sorted[i] = items[k]
	}

	copy(items, sorted)
}

func compareResults(a, b evalResult) int {
	if !a.defined && !b.defined {
		return 0
	}

	if !a.defined {
		return -1
	}

	if !b.defined {
		return 1
	}

	ra, rb := typeRank(a.val), typeRank(b.val)
	if ra != rb {
		return cmp.Compare(ra, rb)
	}

	c, _ := orderedCompare(a.val, b.val)

	return c
}

const (
	rankNull = iota
	rankBool
	rankNumber
	rankString
	rankArray
	rankObject
	rankOther
)

func typeRank(v any) int {
	switch v.(type) {
	case nil:
		return rankNull
	case bool:
		return rankBool
	case float64, int, int64:
		return rankNumber
	case string:
		return rankString
	case []any:
		return rankArray
	case map[string]any:
		return rankObject
	default:
		return rankOther
	}
}

func orderedCompare(a, b any) (int, bool) {
	if af, aok := toFloat(a); aok {
		if bf, bok := toFloat(b); bok {
			return cmp.Compare(af, bf), true
		}

		return 0, false
	}

	if as, aok := a.(string); aok {
		if bs, bok := b.(string); bok {
			return cmp.Compare(as, bs), true
		}

		return 0, false
	}

	if ab, aok := a.(bool); aok {
		if bb, bok := b.(bool); bok {
			return compareBool(ab, bb), true
		}
	}

	return 0, false
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

func valuesEqual(a, b any) bool {
	if af, aok := toFloat(a); aok {
		bf, bok := toFloat(b)
		return bok && af == bf
	}

	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return nonScalarEqual(a, b)
}

func nonScalarEqual(a, b any) bool {
	switch x := a.(type) {
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case []any:
		return slicesEqual(x, b)
	case map[string]any:
		return mapsEqual(x, b)
	default:
		return false
	}
}

func slicesEqual(a []any, b any) bool {
	bs, ok := b.([]any)
	if !ok || len(a) != len(bs) {
		return false
	}

	for i := range a {
		if !valuesEqual(a[i], bs[i]) {
			return false
		}
	}

	return true
}

func mapsEqual(a map[string]any, b any) bool {
	bm, ok := b.(map[string]any)
	if !ok || len(a) != len(bm) {
		return false
	}

	for k, av := range a {
		bv, exists := bm[k]
		if !exists || !valuesEqual(av, bv) {
			return false
		}
	}

	return true
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func fieldKey(f *ProjField, unnamed *int) string {
	if f.Alias != "" {
		return f.Alias
	}

	if pe, ok := f.Expr.(*PathExpr); ok && len(pe.Parts) > 0 && !pe.Parts[len(pe.Parts)-1].IsIndex {
		return pe.Parts[len(pe.Parts)-1].Name
	}

	*unnamed++

	return fmt.Sprintf("$%d", *unnamed)
}

func distinctRows(rows []any) []any {
	seen := make(map[string]bool, len(rows))
	out := make([]any, 0, len(rows))

	for _, row := range rows {
		b, _ := json.Marshal(row)
		key := string(b)

		if seen[key] {
			continue
		}

		seen[key] = true

		out = append(out, row)
	}

	return out
}

func canonicalResultKey(r evalResult) string {
	if !r.defined {
		return "\x00undef"
	}

	b, _ := json.Marshal(r.val)

	return string(b)
}

func sqlPage(rows []any, stmt *Statement) []any {
	if stmt.Offset > 0 {
		if stmt.Offset >= len(rows) {
			return nil
		}

		rows = rows[stmt.Offset:]
	}

	limit := -1
	if stmt.Top > 0 {
		limit = stmt.Top
	}

	if stmt.Limit >= 0 {
		limit = stmt.Limit
	}

	if limit >= 0 && limit < len(rows) {
		rows = rows[:limit]
	}

	return rows
}

func cloneEnv(src rowEnv) rowEnv {
	dst := make(rowEnv, len(src)+1)
	for k, v := range src {
		dst[k] = v
	}

	return dst
}
