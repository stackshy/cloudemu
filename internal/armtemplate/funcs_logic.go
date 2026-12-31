package armtemplate

func addLogic(t map[string]fn) {
	t["if"] = fnIf
	t["and"] = shortCircuit("and", false)
	t["or"] = shortCircuit("or", true)
	t["coalesce"] = fnCoalesce
	t["not"] = eager("not", 1, 1, func(_ *Context, a []any) (any, error) {
		b, err := toBool("not", a[0])
		return !b, err
	})
	t["equals"] = eager("equals", pair, pair, func(_ *Context, a []any) (any, error) { return valuesEqual(a[0], a[1]), nil })
	t["true"] = eager("true", 0, 0, func(_ *Context, _ []any) (any, error) { return true, nil })
	t["false"] = eager("false", 0, 0, func(_ *Context, _ []any) (any, error) { return false, nil })
	t["null"] = eager("null", 0, 0, func(_ *Context, _ []any) (any, error) { return nil, nil }) //nolint:nilnil // null is a valid ARM value
	t["bool"] = eager("bool", 1, 1, func(_ *Context, a []any) (any, error) {
		if i, ok := a[0].(int64); ok {
			return i != 0, nil
		}

		return toBool("bool", a[0])
	})
	t["empty"] = eager("empty", 1, 1, func(_ *Context, a []any) (any, error) { return isEmpty(a[0]), nil })

	addComparisons(t)
}

func addComparisons(t map[string]fn) {
	for name, want := range map[string]func(int) bool{
		"greater":         func(c int) bool { return c > 0 },
		"greaterorequals": func(c int) bool { return c >= 0 },
		"less":            func(c int) bool { return c < 0 },
		"lessorequals":    func(c int) bool { return c <= 0 },
	} {
		t[name] = eager(name, pair, pair, func(_ *Context, a []any) (any, error) {
			c, ok := compare(a[0], a[1])
			if !ok {
				return nil, fnError(name, "the arguments must both be integers or both be strings")
			}

			return want(c), nil
		})
	}
}

func fnIf(c *Context, args []*node) (any, error) {
	if len(args) != triple {
		return nil, invalid("The template function 'if' requires exactly 3 arguments.")
	}

	cond, err := c.eval(args[0])
	if err != nil {
		return nil, err
	}

	b, err := toBool("if", cond)
	if err != nil {
		return nil, err
	}

	if b {
		return c.eval(args[1])
	}

	return c.eval(args[pair])
}

// shortCircuit builds and/or: evaluation stops at the first argument equal to
// stopOn.
func shortCircuit(name string, stopOn bool) fn {
	return func(c *Context, args []*node) (any, error) {
		if len(args) < pair {
			return nil, invalid("The template function '" + name + "' requires at least 2 arguments.")
		}

		for _, a := range args {
			v, err := c.eval(a)
			if err != nil {
				return nil, err
			}

			b, err := toBool(name, v)
			if err != nil {
				return nil, err
			}

			if b == stopOn {
				return stopOn, nil
			}
		}

		return !stopOn, nil
	}
}

func fnCoalesce(c *Context, args []*node) (any, error) {
	for _, a := range args {
		v, err := c.eval(a)
		if err != nil {
			return nil, err
		}

		if v != nil {
			return v, nil
		}
	}

	return nil, nil //nolint:nilnil // every argument was null
}
