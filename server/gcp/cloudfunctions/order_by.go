package cloudfunctions

import (
	"cmp"
	"reflect"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	orderAscending  = "asc"
	orderDescending = "desc"
)

// orderTerm is one field of an orderBy: the way to it through the structs of
// gen2Function, and its direction.
type orderTerm struct {
	index      []int
	descending bool
}

// parseOrderBy reads the orderBy parameter of the v2 list, a comma separated
// list of fields in the syntax of https://google.aip.dev/132#ordering. A field
// sorts ascending unless "desc" follows it, and a dot reaches into a subfield.
func parseOrderBy(raw string) ([]orderTerm, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	var terms []orderTerm

	for _, part := range strings.Split(raw, ",") {
		field, direction, _ := strings.Cut(strings.TrimSpace(part), " ")
		direction = strings.TrimSpace(direction)

		if direction != "" && direction != orderAscending && direction != orderDescending {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"order_by: invalid direction %q of field %q; must be \"asc\" or \"desc\".", direction, field)
		}

		index, ok := sortableField(lowerCamel(field))
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "order_by: cannot sort functions by field %q.", field)
		}

		terms = append(terms, orderTerm{index: index, descending: direction == orderDescending})
	}

	return terms, nil
}

// sortableField finds a field of the v2 Function by its JSON path. Only a field
// with a single value can sort: a message, list or map has no order.
func sortableField(path string) ([]int, bool) {
	var index []int

	at := reflect.TypeFor[gen2Function]()

	for _, name := range strings.Split(path, ".") {
		if at.Kind() != reflect.Struct {
			return nil, false
		}

		i := slices.IndexFunc(reflect.VisibleFields(at), func(f reflect.StructField) bool {
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")

			return f.IsExported() && tag == name
		})
		if i < 0 {
			return nil, false
		}

		index = append(index, i)

		if at = at.Field(i).Type; at.Kind() == reflect.Pointer {
			at = at.Elem()
		}
	}

	switch at.Kind() { //nolint:exhaustive // the other kinds have no order
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int64:
		return index, true
	default:
		return nil, false
	}
}

// sortFunctions orders fns by terms. Functions they do not tell apart are in
// name order, which is also the order without any term.
func sortFunctions(fns []gen2Function, terms []orderTerm) {
	slices.SortFunc(fns, func(a, b gen2Function) int {
		for _, t := range terms {
			c := compareValues(valueAt(&a, t.index), valueAt(&b, t.index))
			if t.descending {
				c = -c
			}

			if c != 0 {
				return c
			}
		}

		return strings.Compare(a.Name, b.Name)
	})
}

// valueAt returns the field of fn at index, the zero value when a message on the
// way to it is unset.
func valueAt(fn *gen2Function, index []int) reflect.Value {
	at := reflect.ValueOf(fn).Elem()

	for _, i := range index {
		at = at.Field(i)

		if at.Kind() == reflect.Pointer {
			if at.IsNil() {
				at = reflect.Zero(at.Type().Elem())
			} else {
				at = at.Elem()
			}
		}
	}

	return at
}

// compareValues compares two values of the same field. False sorts before true.
func compareValues(a, b reflect.Value) int {
	switch {
	case a.CanInt():
		return cmp.Compare(a.Int(), b.Int())
	case a.Kind() == reflect.Bool:
		return cmp.Compare(boolRank(a.Bool()), boolRank(b.Bool()))
	default:
		return strings.Compare(a.String(), b.String())
	}
}

func boolRank(b bool) int {
	if b {
		return 1
	}

	return 0
}
