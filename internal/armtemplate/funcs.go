package armtemplate

import (
	"strconv"
	"strings"
	"sync"
)

// fn is one template function. It receives its unevaluated argument nodes so
// the conditional functions (if, and, or, coalesce) can short-circuit.
type fn func(c *Context, args []*node) (any, error)

// Argument counts above one, named for the arity checks of eager.
const (
	pair   = 2
	triple = 3
)

// varargs marks a function that accepts any number of arguments above its
// minimum.
const varargs = -1

//nolint:gochecknoglobals // lazily built function table, read-only after construction
var (
	funcTable map[string]fn
	funcOnce  sync.Once
)

func lookupFunc(name string) (fn, bool) {
	funcOnce.Do(func() { funcTable = buildTable() })

	f, ok := funcTable[strings.ToLower(name)]

	return f, ok
}

// Supported lists the template functions the evaluator implements, sorted.
func Supported() []string {
	funcOnce.Do(func() { funcTable = buildTable() })

	out := make([]string, 0, len(funcTable))
	for k := range funcTable {
		out = append(out, k)
	}

	sortStrings(out)

	return out
}

// eager wraps f so its arguments are evaluated first and the argument count
// is checked against [minArgs, maxArgs].
func eager(name string, minArgs, maxArgs int, f func(c *Context, a []any) (any, error)) fn {
	return func(c *Context, args []*node) (any, error) {
		if len(args) < minArgs || (maxArgs != varargs && len(args) > maxArgs) {
			return nil, invalid("The template function '" + name + "' has an incorrect number of arguments (" +
				strconv.Itoa(len(args)) + "). Please see https://aka.ms/arm-functions for usage details.")
		}

		vals := make([]any, len(args))

		for i, a := range args {
			v, err := c.eval(a)
			if err != nil {
				return nil, err
			}

			vals[i] = v
		}

		return f(c, vals)
	}
}

func buildTable() map[string]fn {
	t := map[string]fn{}

	addScope(t)
	addStrings(t)
	addLogic(t)
	addMath(t)
	addCollections(t)
	addDateTime(t)
	addCIDR(t)
	addLambda(t)

	return t
}
