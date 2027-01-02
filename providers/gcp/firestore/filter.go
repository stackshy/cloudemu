package firestore

import (
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// buildFilterNode translates a Firestore StructuredQuery where clause into an
// expr AST for the shared evaluator. Its field filters compare by Firestore's
// own rules, which cover more value types than DynamoDB's. A nil filter (or an
// empty composite) yields a nil node, meaning "match every document".
func buildFilterNode(f *driver.FirestoreFilter) (expr.Node, error) {
	if f == nil {
		return nil, nil
	}

	switch f.Kind {
	case driver.FirestoreMatchAll:
		return nil, nil
	case driver.FirestoreCompare:
		return fieldFilterNode(f)
	case driver.FirestoreComposite:
		return compositeFilterNode(f)
	case driver.FirestoreUnary:
		return unaryFilterNode(f)
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unknown filter kind %d", f.Kind)
	}
}

// Relational operators, as the API names them.
const (
	opEqual              = "EQUAL"
	opLessThan           = "LESS_THAN"
	opLessThanOrEqual    = "LESS_THAN_OR_EQUAL"
	opGreaterThan        = "GREATER_THAN"
	opGreaterThanOrEqual = "GREATER_THAN_OR_EQUAL"
	opArrayContains      = "ARRAY_CONTAINS"
)

// compareOps maps the relational Firestore operators onto what they require of
// the comparison of the field with the filter value.
//
//nolint:gochecknoglobals // static lookup table
var compareOps = map[string]func(c int) bool{
	opEqual:              func(c int) bool { return c == 0 },
	opLessThan:           func(c int) bool { return c < 0 },
	opLessThanOrEqual:    func(c int) bool { return c <= 0 },
	opGreaterThan:        func(c int) bool { return c > 0 },
	opGreaterThanOrEqual: func(c int) bool { return c >= 0 },
}

func fieldFilterNode(f *driver.FirestoreFilter) (expr.Node, error) {
	path, want := fieldPathToOperand(f.Path), f.Value
	if f.Path == fieldName {
		path = &expr.PathOperand{Parts: []expr.PathPart{{Name: fieldNameKey}}}
		want = nameOperand(want)
	}

	if f.Op == opNotEqual {
		return notInNode(path, []any{want}), nil
	}

	if keep, ok := compareOps[f.Op]; ok {
		return compareNode(path, want, keep), nil
	}

	if f.Op == opArrayContains {
		return arrayContainsAnyNode(path, []any{want}), nil
	}

	return listFilterNode(path, f, want)
}

// compareNode matches documents whose field has the type of want and compares
// with it as keep requires.
func compareNode(path *expr.PathOperand, want any, keep func(c int) bool) expr.Node {
	return &expr.Match{Path: path, Test: func(v any) bool {
		return firestorevalue.SameType(v, want) && keep(firestorevalue.Compare(v, want))
	}}
}

// listFilterNode handles the array-operand operators IN, NOT_IN and
// ARRAY_CONTAINS_ANY, whose value is a (non-empty) array. It rejects any other
// operator before looking at the value.
func listFilterNode(path *expr.PathOperand, f *driver.FirestoreFilter, operand any) (expr.Node, error) {
	build, ok := map[string]func(*expr.PathOperand, []any) expr.Node{
		opIn:               inNode,
		opNotIn:            notInNode,
		opArrayContainsAny: arrayContainsAnyNode,
	}[f.Op]
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported filter op %q on field %q", f.Op, f.Path)
	}

	// Firestore requires a non-empty array for these operators.
	members, _ := operand.([]any)
	if len(members) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"IN / NOT_IN / ARRAY_CONTAINS_ANY require a non-empty array value")
	}

	return build(path, members), nil
}

// inNode matches documents whose field equals any of the members.
func inNode(path *expr.PathOperand, members []any) expr.Node {
	return &expr.Match{Path: path, Test: func(v any) bool { return equalsAny(v, members) }}
}

// notInNode matches documents whose field is present, non-null, and not equal
// to any member. Firestore excludes absent and null fields from != and not-in
// (a bare negation would wrongly include them).
func notInNode(path *expr.PathOperand, members []any) expr.Node {
	return &expr.Match{Path: path, Test: func(v any) bool { return v != nil && !equalsAny(v, members) }}
}

// arrayContainsAnyNode matches documents whose field is an array holding any of
// the members.
func arrayContainsAnyNode(path *expr.PathOperand, members []any) expr.Node {
	return &expr.Match{Path: path, Test: func(v any) bool {
		elems, _ := v.([]any)

		return slices.ContainsFunc(elems, func(e any) bool { return equalsAny(e, members) })
	}}
}

func equalsAny(v any, members []any) bool {
	return slices.ContainsFunc(members, func(m any) bool { return firestorevalue.Compare(v, m) == 0 })
}

func compositeFilterNode(cf *driver.FirestoreFilter) (expr.Node, error) {
	if cf.Op != opAnd && cf.Op != opOr {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported composite op %q", cf.Op)
	}

	var node expr.Node

	for i := range cf.Filters {
		child, err := buildFilterNode(&cf.Filters[i])
		if err != nil {
			return nil, err
		}

		if child == nil {
			// A match-all sub-filter absorbs an OR (always true) but is a no-op
			// in an AND.
			if cf.Op == opOr {
				return nil, nil
			}

			continue
		}

		if node == nil {
			node = child
			continue
		}

		node = combine(cf.Op, node, child)
	}

	return node, nil
}

func combine(op string, left, right expr.Node) expr.Node {
	if op == opOr {
		return &expr.Or{Left: left, Right: right}
	}

	return &expr.And{Left: left, Right: right}
}

func unaryFilterNode(uf *driver.FirestoreFilter) (expr.Node, error) {
	path := fieldPathToOperand(uf.Path)

	switch uf.Op {
	case "IS_NULL":
		return &expr.Comparison{Op: "=", Left: path, Right: &expr.ValueOperand{Value: nil}}, nil
	case "IS_NOT_NULL":
		return &expr.Comparison{Op: "<>", Left: path, Right: &expr.ValueOperand{Value: nil}}, nil
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"unsupported unary op %q (IS_NAN/IS_NOT_NAN are not modeled)", uf.Op)
	}
}

func fieldPathToOperand(path string) *expr.PathOperand {
	segments := firestorevalue.SplitFieldPath(path)

	parts := make([]expr.PathPart, 0, len(segments))
	for _, name := range segments {
		parts = append(parts, expr.PathPart{Name: name})
	}

	return &expr.PathOperand{Parts: parts}
}
