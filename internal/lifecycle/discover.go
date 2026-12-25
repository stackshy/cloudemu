package lifecycle

import (
	"errors"
	"io"
	"reflect"
)

// Discover returns the exported fields of the struct p points to that
// implement io.Closer, each value once, in field order. A provider's Close
// closes them, the way snapshot.Discover finds what it saves, so a service
// that starts background work is stopped with no hand-kept list.
func Discover(p any) []io.Closer {
	v := structValue(reflect.ValueOf(p))
	if !v.IsValid() {
		return nil
	}

	var out []io.Closer

	seen := map[io.Closer]bool{}

	for i := range v.NumField() {
		c, ok := fieldCloser(v, i)
		if !ok || seen[c] {
			continue
		}

		seen[c] = true

		out = append(out, c)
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

// fieldCloser returns field i of v when it is exported, set, implements
// io.Closer and can key a map.
func fieldCloser(v reflect.Value, i int) (io.Closer, bool) {
	if !v.Type().Field(i).IsExported() {
		return nil, false
	}

	fv := v.Field(i)
	if (fv.Kind() == reflect.Pointer || fv.Kind() == reflect.Interface) && fv.IsNil() {
		return nil, false
	}

	c, ok := fv.Interface().(io.Closer)
	if !ok || !hashable(fv) {
		return nil, false
	}

	return c, true
}

// CloseAll closes every closer, even when one fails, and joins the errors.
func CloseAll(closers ...io.Closer) error {
	var errs []error

	for _, c := range closers {
		if err := c.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// hashable reports whether the field's dynamic value can key a map.
func hashable(fv reflect.Value) bool {
	if fv.Kind() == reflect.Interface {
		fv = fv.Elem()
	}

	return fv.Comparable()
}
