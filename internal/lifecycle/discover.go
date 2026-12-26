package lifecycle

import (
	"errors"
	"io"
	"reflect"
	"slices"

	"github.com/stackshy/cloudemu/v2/config"
)

// Parts are the services of a provider that have a life of their own.
type Parts struct {
	// Closers run background work that Close stops.
	Closers []io.Closer
	// Tickables do time-driven work on the serve ticker.
	Tickables []config.Tickable
}

// Discover returns the exported fields of the struct p points to that
// implement io.Closer or config.Tickable, in field order. A provider closes
// and ticks what it finds here, the way snapshot.Discover finds what it saves,
// so a new service needs no hand-kept list. Engines are not among them: a
// provider has no engine field, and an engine belongs to whoever passed it in.
func Discover(p any) Parts {
	v := structValue(reflect.ValueOf(p))
	if !v.IsValid() {
		return Parts{}
	}

	var out Parts

	for i := range v.NumField() {
		fv := v.Field(i)
		if !v.Type().Field(i).IsExported() || isNil(fv) {
			continue
		}

		if c, ok := fv.Interface().(io.Closer); ok {
			out.Closers = append(out.Closers, c)
		}

		if t, ok := fv.Interface().(config.Tickable); ok {
			out.Tickables = append(out.Tickables, t)
		}
	}

	return out
}

// structValue follows pointers to a struct, or returns the zero Value.
func structValue(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}
		}

		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		return reflect.Value{}
	}

	return v
}

func isNil(v reflect.Value) bool {
	return (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil()
}

// CloseAll closes each distinct closer of lists once, last found first, even
// when one fails, and joins the errors. The regions of a cloud share their
// global services, so a list per region may hold the same closer.
func CloseAll(lists ...[]io.Closer) error {
	var errs []error

	for _, c := range slices.Backward(distinct(lists)) {
		if err := c.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// Ticks returns each distinct Tickable of lists once, ordered by phase (see
// config.TickPhaser), and within a phase as found.
func Ticks(lists ...[]config.Tickable) []config.Tickable {
	out := distinct(lists)

	slices.SortStableFunc(out, func(a, b config.Tickable) int { return tickPhase(a) - tickPhase(b) })

	return out
}

func tickPhase(t config.Tickable) int {
	if p, ok := t.(config.TickPhaser); ok {
		return p.TickPhase()
	}

	return config.TickPhaseProduce
}

// distinct joins lists and keeps the first of equal values. A value that
// cannot be compared, such as a func, equals none.
func distinct[T any](lists [][]T) []T {
	var out []T

	seen := map[any]bool{}

	for _, v := range slices.Concat(lists...) {
		if reflect.ValueOf(v).Comparable() {
			if seen[v] {
				continue
			}

			seen[v] = true
		}

		out = append(out, v)
	}

	return out
}
