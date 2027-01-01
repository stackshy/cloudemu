package memstore

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
)

// CloneTree deep-copies a JSON-shaped tree: map[string]any, []any,
// json.RawMessage and the scalars encoding/json decodes into. It is the
// clone of a stored field that holds free-form JSON (a clonegen field tagged
// //clonegen:tree). Other maps, slices, arrays and pointers are copied
// element by element through reflection; structs are copied by value with
// their exported fields cloned the same way, so a struct's unexported
// reference fields stay shared. The result has the dynamic type of v, nil
// maps and slices included.
func CloneTree(v any) any {
	switch x := v.(type) {
	case nil, string, bool, float64, float32, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, json.Number:
		return v
	case map[string]any:
		return cloneObject(x)
	case []any:
		return cloneArray(x)
	case json.RawMessage:
		return slices.Clone(x)
	case []byte:
		return slices.Clone(x)
	case map[string]string:
		return maps.Clone(x)
	case []string:
		return slices.Clone(x)
	}

	return cloneValue(reflect.ValueOf(v)).Interface()
}

func cloneObject(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}

	out := make(map[string]any, len(m))
	for k, e := range m {
		out[k] = CloneTree(e)
	}

	return out
}

func cloneArray(a []any) []any {
	if a == nil {
		return nil
	}

	out := make([]any, len(a))
	for i, e := range a {
		out[i] = CloneTree(e)
	}

	return out
}

// cloneValue is the reflection path of CloneTree for typed containers.
func cloneValue(v reflect.Value) reflect.Value {
	switch v.Kind() { //nolint:exhaustive // scalars, strings, channels and funcs are returned as they are
	case reflect.Map:
		return cloneMapValue(v)
	case reflect.Slice:
		return cloneSliceValue(v)
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(cloneValue(v.Index(i)))
		}

		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}

		out := reflect.New(v.Type().Elem())
		out.Elem().Set(cloneValue(v.Elem()))

		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}

		out := reflect.New(v.Type()).Elem()
		out.Set(cloneValue(v.Elem()))

		return out
	case reflect.Struct:
		return cloneStructValue(v)
	default:
		return v
	}
}

func cloneSliceValue(v reflect.Value) reflect.Value {
	if v.IsNil() {
		return v
	}

	out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
	for i := range v.Len() {
		out.Index(i).Set(cloneValue(v.Index(i)))
	}

	return out
}

func cloneMapValue(v reflect.Value) reflect.Value {
	if v.IsNil() {
		return v
	}

	out := reflect.MakeMapWithSize(v.Type(), v.Len())
	for it := v.MapRange(); it.Next(); {
		out.SetMapIndex(it.Key(), cloneValue(it.Value()))
	}

	return out
}

func cloneStructValue(v reflect.Value) reflect.Value {
	out := reflect.New(v.Type()).Elem()
	out.Set(v)

	for i := range v.NumField() {
		if out.Field(i).CanSet() {
			out.Field(i).Set(cloneValue(v.Field(i)))
		}
	}

	return out
}
