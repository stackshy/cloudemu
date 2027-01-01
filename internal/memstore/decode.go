package memstore

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

const jsonNull = "null"

// Decode reads saved state into the value v points to. It is json.Unmarshal,
// except that a json.RawMessage field that was nil comes back nil:
// encoding/json writes it as null, reads that as the four bytes "null", and the
// restored resource would show a field nobody set. A field with omitempty is
// kept as it is, because its null was a value. So is an element of a map or a
// slice.
func Decode(data []byte, v any) error {
	if err := json.Unmarshal(data, v); err != nil {
		return err
	}

	rawTypes{}.dropNulls(reflect.ValueOf(v))

	return nil
}

//nolint:gochecknoglobals // the type, computed once
var rawType = reflect.TypeFor[json.RawMessage]()

// rawTypes remembers for one Decode which types can hold a raw field that a nil
// comes back into as null. Most types hold none, and their values are not
// walked.
type rawTypes map[reflect.Type]bool

// dropNulls sets every raw field of v that reads null to nil. It writes a map
// element back, so v must be addressable where it holds one by value.
func (r rawTypes) dropNulls(v reflect.Value) {
	if !v.IsValid() || !r.holds(v.Type()) {
		return
	}

	switch v.Kind() { //nolint:exhaustive // no other kind holds a field
	case reflect.Pointer:
		r.dropNulls(v.Elem())
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			r.dropNulls(v.Index(i))
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(it.Value())
			r.dropNulls(e)
			v.SetMapIndex(it.Key(), e)
		}
	case reflect.Struct:
		r.dropFields(v)
	}
}

func (r rawTypes) dropFields(v reflect.Value) {
	for i := range v.NumField() {
		f := v.Type().Field(i)

		switch {
		case !decoded(&f):
		case f.Type != rawType:
			r.dropNulls(v.Field(i))
		case !omitsEmpty(&f) && string(v.Field(i).Bytes()) == jsonNull:
			v.Field(i).SetZero()
		}
	}
}

func (r rawTypes) holds(t reflect.Type) bool {
	found, known := r[t]
	if !known {
		found = findRaw(t, map[reflect.Type]bool{})
		r[t] = found
	}

	return found
}

func findRaw(t reflect.Type, seen map[reflect.Type]bool) bool {
	if slices.Contains([]reflect.Kind{reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map}, t.Kind()) {
		return findRaw(t.Elem(), seen)
	}

	if t.Kind() != reflect.Struct || seen[t] {
		return false
	}

	seen[t] = true

	for i := range t.NumField() {
		f := t.Field(i)

		if decoded(&f) && (f.Type == rawType && !omitsEmpty(&f) || findRaw(f.Type, seen)) {
			return true
		}
	}

	return false
}

// decoded reports whether encoding/json sets the field. The exported fields of
// an unexported embedded struct are set, those of a pointer to one are not.
func decoded(f *reflect.StructField) bool {
	return f.IsExported() || f.Anonymous && f.Type.Kind() == reflect.Struct
}

func omitsEmpty(f *reflect.StructField) bool {
	_, opts, _ := strings.Cut(f.Tag.Get("json"), ",")

	return strings.Contains(opts, "omitempty")
}
