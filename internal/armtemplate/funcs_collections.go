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
	t["intersection"] = eager("intersection", pair, varargs, fnIntersection)
	t["flatten"] = eager("flatten", 1, 1, fnFlatten)
	t["items"] = eager("items", 1, 1, fnItems)
	t["objectkeys"] = eager("objectKeys", 1, 1, fnObjectKeys)
	t["shallowmerge"] = eager("shallowMerge", 1, 1, fnShallowMerge)
	t["tryget"] = eager("tryGet", pair, varargs, fnTryGet)
	t["indexfromend"] = eager("indexFromEnd", pair, pair, fnIndexFromEnd)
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

func fnIntersection(_ *Context, a []any) (any, error) {
	if _, ok := a[0].(map[string]any); ok {
		return intersectObjects(a)
	}

	return intersectArrays(a)
}

func intersectObjects(a []any) (any, error) {
	first, _ := a[0].(map[string]any)
	rest := make([]map[string]any, 0, len(a)-1)

	for _, v := range a[1:] {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fnError("intersection", "all arguments must be objects")
		}

		rest = append(rest, m)
	}

	out := map[string]any{}

	for k, val := range first {
		if allContainPair(rest, k, val) {
			out[k] = val
		}
	}

	return out, nil
}

func allContainPair(objs []map[string]any, key string, want any) bool {
	for _, m := range objs {
		got, ok := property(m, key)
		if !ok || !valuesEqual(got, want) {
			return false
		}
	}

	return true
}

func intersectArrays(a []any) (any, error) {
	first, ok := a[0].([]any)
	if !ok {
		return nil, fnError("intersection", "all arguments must be arrays or all objects")
	}

	rest := make([][]any, 0, len(a)-1)

	for _, v := range a[1:] {
		arr, ok := v.([]any)
		if !ok {
			return nil, fnError("intersection", "all arguments must be arrays or all objects")
		}

		rest = append(rest, arr)
	}

	out := []any{}

	for _, item := range first {
		if !containsValue(out, item) && allContainValue(rest, item) {
			out = append(out, item)
		}
	}

	return out, nil
}

func allContainValue(arrays [][]any, want any) bool {
	for _, arr := range arrays {
		if !containsValue(arr, want) {
			return false
		}
	}

	return true
}

func fnFlatten(_ *Context, a []any) (any, error) {
	arr, ok := a[0].([]any)
	if !ok {
		return nil, fnError("flatten", "the argument must be an array")
	}

	out := []any{}

	for _, item := range arr {
		if sub, isArr := item.([]any); isArr {
			out = append(out, sub...)
			continue
		}

		out = append(out, item)
	}

	return out, nil
}

func fnItems(_ *Context, a []any) (any, error) {
	m, ok := a[0].(map[string]any)
	if !ok {
		return nil, fnError("items", "the argument must be an object")
	}

	keys := keysOf(m)
	out := make([]any, len(keys))

	for i, k := range keys {
		out[i] = map[string]any{"key": k, "value": m[k]}
	}

	return out, nil
}

func fnObjectKeys(_ *Context, a []any) (any, error) {
	m, ok := a[0].(map[string]any)
	if !ok {
		return nil, fnError("objectKeys", "the argument must be an object")
	}

	keys := keysOf(m)
	out := make([]any, len(keys))

	for i, k := range keys {
		out[i] = k
	}

	return out, nil
}

func fnShallowMerge(_ *Context, a []any) (any, error) {
	arr, ok := a[0].([]any)
	if !ok {
		return nil, fnError("shallowMerge", "the argument must be an array of objects")
	}

	out := map[string]any{}

	for _, item := range arr {
		m, isObj := item.(map[string]any)
		if !isObj {
			return nil, fnError("shallowMerge", "every element must be an object")
		}

		for k, v := range m {
			out[k] = v
		}
	}

	return out, nil
}

func fnTryGet(_ *Context, a []any) (any, error) {
	cur := a[0]

	for _, step := range a[1:] {
		next, ok := stepValue(cur, step)
		if !ok {
			return nil, nil //nolint:nilnil // tryGet returns null when path is absent
		}

		cur = next
	}

	return cur, nil
}

func stepValue(cur, step any) (any, bool) {
	switch c := cur.(type) {
	case map[string]any:
		key, ok := step.(string)
		if !ok {
			return nil, false
		}

		return property(c, key)
	case []any:
		idx, err := toInt("tryGet", step)
		if err != nil || idx < 0 || idx >= int64(len(c)) {
			return nil, false
		}

		return c[idx], true
	default:
		return nil, false
	}
}

func fnIndexFromEnd(_ *Context, a []any) (any, error) {
	rev, err := toInt("indexFromEnd", a[1])
	if err != nil {
		return nil, err
	}

	switch target := a[0].(type) {
	case []any:
		if rev < 1 || rev > int64(len(target)) {
			return nil, fnError("indexFromEnd", "the reverse index is out of range for the array")
		}

		return target[int64(len(target))-rev], nil
	case string:
		if rev < 1 || rev > int64(len(target)) {
			return nil, fnError("indexFromEnd", "the reverse index is out of range for the string")
		}

		pos := int64(len(target)) - rev

		return target[pos : pos+1], nil
	default:
		return nil, fnError("indexFromEnd", "the first argument must be a string or array")
	}
}
