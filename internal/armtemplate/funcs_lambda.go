package armtemplate

import (
	"slices"
	"strings"
)

func addLambda(t map[string]fn) {
	t["lambda"] = func(_ *Context, _ []*node) (any, error) {
		return nil, invalid("The template function 'lambda' can only be used inside filter, map, reduce, sort, toObject, mapValues or groupBy.")
	}
	t["lambdavariables"] = eager("lambdaVariables", 1, 1, fnLambdaVariables)
	t["filter"] = fnFilter
	t["map"] = fnMap
	t["reduce"] = fnReduce
	t["sort"] = fnSort
	t["toobject"] = fnToObject
	t["mapvalues"] = fnMapValues
	t["groupby"] = fnGroupBy
}

func fnLambdaVariables(c *Context, a []any) (any, error) {
	name := toStr(a[0])

	v, ok := c.lambdaVar(name)
	if !ok {
		return nil, fnError("lambdaVariables", "the lambda variable "+Quote(name)+" is not defined")
	}

	return v, nil
}

type lambdaExpr struct {
	params []string
	body   *node
}

func parseLambdaArg(fnName string, n *node, minParams, maxParams int) (lambdaExpr, error) {
	if n.kind != nodeCall || !strings.EqualFold(n.str, "lambda") {
		return lambdaExpr{}, fnError(fnName, "expected a lambda(...) expression")
	}

	if len(n.args) < pair {
		return lambdaExpr{}, fnError(fnName, "lambda() requires at least one variable name and a body expression")
	}

	paramCount := len(n.args) - 1
	if paramCount < minParams || paramCount > maxParams {
		return lambdaExpr{}, fnError(fnName, "lambda() has an unexpected number of variables")
	}

	params := make([]string, paramCount)

	for i := range paramCount {
		if n.args[i].kind != nodeString {
			return lambdaExpr{}, fnError(fnName, "lambda() variable names must be string literals")
		}

		for _, prev := range params[:i] {
			if strings.EqualFold(prev, n.args[i].str) {
				return lambdaExpr{}, fnError(fnName, "duplicate lambda variable name")
			}
		}

		params[i] = n.args[i].str
	}

	return lambdaExpr{params: params, body: n.args[len(n.args)-1]}, nil
}

func (l lambdaExpr) eval(c *Context, values ...any) (any, error) {
	if len(values) < len(l.params) {
		return nil, invalid("lambda() expected more arguments")
	}

	scope := make(map[string]any, len(l.params))
	for i := 0; i < len(l.params) && i < len(values); i++ {
		scope[l.params[i]] = values[i]
	}

	c.pushLambda(scope)
	defer c.popLambda()

	return c.eval(l.body)
}

func evalArrayArg(c *Context, fnName string, n *node) ([]any, error) {
	v, err := c.eval(n)
	if err != nil {
		return nil, err
	}

	arr, ok := v.([]any)
	if !ok {
		return nil, fnError(fnName, "the first argument must be an array")
	}

	return arr, nil
}

func evalObjectArg(c *Context, fnName string, n *node) (map[string]any, error) {
	v, err := c.eval(n)
	if err != nil {
		return nil, err
	}

	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fnError(fnName, "the first argument must be an object")
	}

	return obj, nil
}

func fnFilter(c *Context, args []*node) (any, error) {
	if len(args) != pair {
		return nil, invalid("The template function 'filter' requires exactly 2 arguments.")
	}

	arr, err := evalArrayArg(c, "filter", args[0])
	if err != nil {
		return nil, err
	}

	pred, err := parseLambdaArg("filter", args[1], 1, pair)
	if err != nil {
		return nil, err
	}

	out := []any{}

	for i, item := range arr {
		res, err := pred.eval(c, item, int64(i))
		if err != nil {
			return nil, err
		}

		keep, err := toBool("filter", res)
		if err != nil {
			return nil, err
		}

		if keep {
			out = append(out, item)
		}
	}

	return out, nil
}

func fnMap(c *Context, args []*node) (any, error) {
	if len(args) != pair {
		return nil, invalid("The template function 'map' requires exactly 2 arguments.")
	}

	arr, err := evalArrayArg(c, "map", args[0])
	if err != nil {
		return nil, err
	}

	mapper, err := parseLambdaArg("map", args[1], 1, pair)
	if err != nil {
		return nil, err
	}

	out := make([]any, len(arr))

	for i, item := range arr {
		res, err := mapper.eval(c, item, int64(i))
		if err != nil {
			return nil, err
		}

		out[i] = res
	}

	return out, nil
}

func fnReduce(c *Context, args []*node) (any, error) {
	if len(args) != triple {
		return nil, invalid("The template function 'reduce' requires exactly 3 arguments.")
	}

	arr, err := evalArrayArg(c, "reduce", args[0])
	if err != nil {
		return nil, err
	}

	acc, err := c.eval(args[1])
	if err != nil {
		return nil, err
	}

	reducer, err := parseLambdaArg("reduce", args[pair], pair, triple)
	if err != nil {
		return nil, err
	}

	for i, item := range arr {
		acc, err = reducer.eval(c, acc, item, int64(i))
		if err != nil {
			return nil, err
		}
	}

	return acc, nil
}

func fnSort(c *Context, args []*node) (any, error) {
	if len(args) != pair {
		return nil, invalid("The template function 'sort' requires exactly 2 arguments.")
	}

	arr, err := evalArrayArg(c, "sort", args[0])
	if err != nil {
		return nil, err
	}

	lessFn, err := parseLambdaArg("sort", args[1], pair, pair)
	if err != nil {
		return nil, err
	}

	out := append([]any{}, arr...)

	var sortErr error

	slices.SortStableFunc(out, func(a, b any) int {
		if sortErr != nil {
			return 0
		}

		lessAB, err := evalSortLess(c, lessFn, a, b)
		if err != nil {
			sortErr = err
			return 0
		}

		if lessAB {
			return -1
		}

		lessBA, err := evalSortLess(c, lessFn, b, a)
		if err != nil {
			sortErr = err
			return 0
		}

		if lessBA {
			return 1
		}

		return 0
	})

	if sortErr != nil {
		return nil, sortErr
	}

	return out, nil
}

func evalSortLess(c *Context, lessFn lambdaExpr, a, b any) (bool, error) {
	v, err := lessFn.eval(c, a, b)
	if err != nil {
		return false, err
	}

	return toBool("sort", v)
}

func fnToObject(c *Context, args []*node) (any, error) {
	if len(args) != pair && len(args) != triple {
		return nil, invalid("The template function 'toObject' requires 2 or 3 arguments.")
	}

	arr, err := evalArrayArg(c, "toObject", args[0])
	if err != nil {
		return nil, err
	}

	keyFn, valFn, err := parseToObjectLambdas(args)
	if err != nil {
		return nil, err
	}

	out := make(map[string]any, len(arr))
	seen := make(map[string]struct{}, len(arr))

	for i, item := range arr {
		key, val, err := evalToObjectEntry(c, keyFn, valFn, item, int64(i))
		if err != nil {
			return nil, err
		}

		lower := strings.ToLower(key)
		if _, dup := seen[lower]; dup {
			return nil, fnError("toObject", "duplicate key "+Quote(key))
		}

		seen[lower] = struct{}{}
		out[key] = val
	}

	return out, nil
}

func parseToObjectLambdas(args []*node) (keyFn lambdaExpr, valFn *lambdaExpr, err error) {
	keyFn, err = parseLambdaArg("toObject", args[1], 1, pair)
	if err != nil {
		return lambdaExpr{}, nil, err
	}

	if len(args) == triple {
		parsed, perr := parseLambdaArg("toObject", args[pair], 1, pair)
		if perr != nil {
			return lambdaExpr{}, nil, perr
		}

		valFn = &parsed
	}

	return keyFn, valFn, nil
}

func evalToObjectEntry(c *Context, keyFn lambdaExpr, valFn *lambdaExpr, item any, idx int64) (key string, val any, err error) {
	kv, err := keyFn.eval(c, item, idx)
	if err != nil {
		return "", nil, err
	}

	key, ok := kv.(string)
	if !ok {
		return "", nil, fnError("toObject", "key selector must evaluate to a string")
	}

	val = item
	if valFn != nil {
		val, err = valFn.eval(c, item, idx)
		if err != nil {
			return "", nil, err
		}
	}

	return key, val, nil
}

func fnMapValues(c *Context, args []*node) (any, error) {
	if len(args) != pair {
		return nil, invalid("The template function 'mapValues' requires exactly 2 arguments.")
	}

	obj, err := evalObjectArg(c, "mapValues", args[0])
	if err != nil {
		return nil, err
	}

	mapper, err := parseLambdaArg("mapValues", args[1], 1, 1)
	if err != nil {
		return nil, err
	}

	out := make(map[string]any, len(obj))

	for _, k := range keysOf(obj) {
		val, err := mapper.eval(c, obj[k])
		if err != nil {
			return nil, err
		}

		out[k] = val
	}

	return out, nil
}

func fnGroupBy(c *Context, args []*node) (any, error) {
	if len(args) != pair {
		return nil, invalid("The template function 'groupBy' requires exactly 2 arguments.")
	}

	arr, err := evalArrayArg(c, "groupBy", args[0])
	if err != nil {
		return nil, err
	}

	keyFn, err := parseLambdaArg("groupBy", args[1], 1, 1)
	if err != nil {
		return nil, err
	}

	out := map[string]any{}
	canonical := map[string]string{}

	for _, item := range arr {
		kv, err := keyFn.eval(c, item)
		if err != nil {
			return nil, err
		}

		key, ok := kv.(string)
		if !ok {
			return nil, fnError("groupBy", "key selector must evaluate to a string")
		}

		lower := strings.ToLower(key)
		if existingKey, seen := canonical[lower]; seen {
			key = existingKey
		} else {
			canonical[lower] = key
		}

		existing, _ := out[key].([]any)
		out[key] = append(existing, item)
	}

	return out, nil
}
