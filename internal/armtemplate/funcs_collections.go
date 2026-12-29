package armtemplate

import "strings"

func addCollections(t map[string]fn) {
	t["length"] = eager("length", 1, 1, func(_ *Context, a []any) (any, error) {
		switch v := a[0].(type) {
		case string:
			return int64(len(v)), nil
		case []any:
			return int64(len(v)), nil
		case map[string]any:
			return int64(len(v)), nil
		default:
			return nil, fnError("length", "the argument must be a string, array or object")
		}
	})
	t["contains"] = eager("contains", pair, pair, fnContains)
	t["createarray"] = eager("createArray", 0, varargs, func(_ *Context, a []any) (any, error) {
		return append([]any{}, a...), nil
	})
	t["array"] = eager("array", 1, 1, func(_ *Context, a []any) (any, error) {
		if arr, ok := a[0].([]any); ok {
			return arr, nil
		}

		return []any{a[0]}, nil
	})
	t["createobject"] = eager("createObject", 0, varargs, fnCreateObject)
	t["union"] = eager("union", pair, varargs, fnUnion)
	t["first"] = eager("first", 1, 1, func(_ *Context, a []any) (any, error) { return edge("first", a[0], true) })
	t["last"] = eager("last", 1, 1, func(_ *Context, a []any) (any, error) { return edge("last", a[0], false) })
	t["take"] = eager("take", pair, pair, func(_ *Context, a []any) (any, error) { return takeSkip("take", a, true) })
	t["skip"] = eager("skip", pair, pair, func(_ *Context, a []any) (any, error) { return takeSkip("skip", a, false) })
}

func fnCreateObject(_ *Context, a []any) (any, error) {
	if len(a)%pair != 0 {
		return nil, fnError("createObject", "arguments must be key/value pairs")
	}

	out := map[string]any{}
	for i := 0; i < len(a); i += pair {
		out[toStr(a[i])] = a[i+1]
	}

	return out, nil
}

func fnContains(_ *Context, a []any) (any, error) {
	switch c := a[0].(type) {
	case string:
		return strings.Contains(c, toStr(a[1])), nil
	case []any:
		return containsValue(c, a[1]), nil
	case map[string]any:
		_, ok := property(c, toStr(a[1]))
		return ok, nil
	default:
		return nil, fnError("contains", "the first argument must be a string, array or object")
	}
}

func fnUnion(_ *Context, a []any) (any, error) {
	if _, ok := a[0].(map[string]any); ok {
		return unionObjects(a)
	}

	return unionArrays(a)
}

func unionObjects(a []any) (any, error) {
	out := map[string]any{}

	for _, v := range a {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fnError("union", "all arguments must be objects")
		}

		for k, e := range m {
			out[k] = e
		}
	}

	return out, nil
}

func unionArrays(a []any) (any, error) {
	out := []any{}

	for _, v := range a {
		arr, ok := v.([]any)
		if !ok {
			return nil, fnError("union", "all arguments must be arrays or all objects")
		}

		for _, e := range arr {
			if !containsValue(out, e) {
				out = append(out, e)
			}
		}
	}

	return out, nil
}

func edge(name string, v any, first bool) (any, error) {
	switch t := v.(type) {
	case string:
		if t == "" {
			return "", nil
		}

		if first {
			return t[:1], nil
		}

		return t[len(t)-1:], nil
	case []any:
		if len(t) == 0 {
			return nil, nil //nolint:nilnil // first/last of an empty array is null
		}

		if first {
			return t[0], nil
		}

		return t[len(t)-1], nil
	default:
		return nil, fnError(name, "the argument must be a string or array")
	}
}

func takeSkip(name string, a []any, take bool) (any, error) {
	n, err := toInt(name, a[1])
	if err != nil {
		return nil, err
	}

	n = max(n, 0)

	if s, ok := a[0].(string); ok {
		n = min(n, int64(len(s)))

		if take {
			return s[:n], nil
		}

		return s[n:], nil
	}

	arr, ok := a[0].([]any)
	if !ok {
		return nil, fnError(name, "the first argument must be a string or array")
	}

	n = min(n, int64(len(arr)))

	if take {
		return append([]any{}, arr[:n]...), nil
	}

	return append([]any{}, arr[n:]...), nil
}
