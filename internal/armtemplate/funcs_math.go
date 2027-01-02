package armtemplate

import (
	"math"
	"strconv"
	"strings"
)

func addMath(t map[string]fn) {
	addArithmetic(t)

	t["int"] = eager("int", 1, 1, func(_ *Context, a []any) (any, error) { return toInt("int", a[0]) })
	t["float"] = eager("float", 1, 1, fnFloat)
	t["min"] = eager("min", 1, varargs, func(_ *Context, a []any) (any, error) {
		return extreme("min", a, func(x, y int64) bool { return x < y })
	})
	t["max"] = eager("max", 1, varargs, func(_ *Context, a []any) (any, error) {
		return extreme("max", a, func(x, y int64) bool { return x > y })
	})
	t["range"] = eager("range", pair, pair, fnRange)
}

func addArithmetic(t map[string]fn) {
	ops := map[string]func(a, b int64) (int64, bool){
		"add": func(a, b int64) (int64, bool) { return a + b, true },
		"sub": func(a, b int64) (int64, bool) { return a - b, true },
		"mul": func(a, b int64) (int64, bool) { return a * b, true },
		"div": func(a, b int64) (int64, bool) { return a / nonZero(b), b != 0 },
		"mod": func(a, b int64) (int64, bool) { return a % nonZero(b), b != 0 },
	}

	for name, op := range ops {
		t[name] = eager(name, pair, pair, func(_ *Context, a []any) (any, error) {
			x, err := toInt(name, a[0])
			if err != nil {
				return nil, err
			}

			y, err := toInt(name, a[1])
			if err != nil {
				return nil, err
			}

			r, ok := op(x, y)
			if !ok {
				return nil, fnError(name, "division by zero")
			}

			return r, nil
		})
	}
}

// nonZero returns n, or 1 for 0, so the caller can divide before it reports
// the division by zero.
func nonZero(n int64) int64 {
	if n == 0 {
		return 1
	}

	return n
}

func fnRange(_ *Context, a []any) (any, error) {
	start, err := toInt("range", a[0])
	if err != nil {
		return nil, err
	}

	n, err := toInt("range", a[1])
	if err != nil || n < 0 {
		return nil, fnError("range", "the count must be a non-negative integer")
	}

	out := make([]any, n)
	for i := range out {
		out[i] = start + int64(i)
	}

	return out, nil
}

// extreme returns the integer among a (or among the one array argument) that
// better is true against every other.
func extreme(name string, a []any, better func(x, y int64) bool) (any, error) {
	vals := a
	if arr, ok := a[0].([]any); ok && len(a) == 1 {
		vals = arr
	}

	if len(vals) == 0 {
		return nil, fnError(name, "at least one value is required")
	}

	best, err := toInt(name, vals[0])
	if err != nil {
		return nil, err
	}

	for _, v := range vals[1:] {
		i, err := toInt(name, v)
		if err != nil {
			return nil, err
		}

		if better(i, best) {
			best = i
		}
	}

	return best, nil
}

func fnFloat(_ *Context, a []any) (any, error) {
	var (
		f   float64
		err error
	)

	switch v := a[0].(type) {
	case int64:
		f = float64(v)
	case float64:
		f = v
	case string:
		f, err = strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return nil, fnError("float", "the value '"+v+"' is not a valid floating-point number")
		}
	default:
		return nil, fnError("float", "expected a number or string argument")
	}

	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, fnError("float", "the value is not a finite number")
	}

	return f, nil
}
