package firestore

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// sqlNotEqual is the not-equal operator of the shared evaluator.
const sqlNotEqual = "<>"

// buildFilterNode translates a Firestore StructuredQuery where clause into an
// expr AST, reusing the shared type-aware evaluator. A nil filter (or an empty
// composite) yields a nil node, meaning "match every document".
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

// firestoreCompareOps maps the relational Firestore operators onto expr
// comparison operators.
//
//nolint:gochecknoglobals // static lookup table
var firestoreCompareOps = map[string]string{
	"EQUAL":                 "=",
	"LESS_THAN":             "<",
	"LESS_THAN_OR_EQUAL":    "<=",
	"GREATER_THAN":          ">",
	"GREATER_THAN_OR_EQUAL": ">=",
}

func fieldFilterNode(f *driver.FirestoreFilter) (expr.Node, error) {
	path, operand := fieldPathToOperand(f.Path), f.Value
	if f.Path == fieldName {
		path = &expr.PathOperand{Parts: []expr.PathPart{{Name: fieldNameKey}}}
		operand = nameOperand(operand)
	}

	val := &expr.ValueOperand{Value: operand}

	if f.Op == opNotEqual {
		return notEqualNode(path, val), nil
	}

	if op, ok := firestoreCompareOps[f.Op]; ok {
		return &expr.Comparison{Op: op, Left: path, Right: val}, nil
	}

	if f.Op == "ARRAY_CONTAINS" {
		return arrayContainsNode(path, &expr.Contains{Path: path, Operand: val}), nil
	}

	return listFilterNode(path, f.Op, operand)
}

// notEqualNode matches documents whose field is present, non-null, and not
// equal to the value. Firestore excludes absent and null fields from a !=
// filter (a bare negation would wrongly include them), mirroring notInNode.
func notEqualNode(path *expr.PathOperand, val *expr.ValueOperand) expr.Node {
	presentAndNotNull := &expr.Comparison{Op: sqlNotEqual, Left: path, Right: &expr.ValueOperand{Value: nil}}
	notEqual := &expr.Comparison{Op: sqlNotEqual, Left: path, Right: val}

	return &expr.And{Left: presentAndNotNull, Right: notEqual}
}

// listFilterNode handles the array-operand operators IN, NOT_IN and
// ARRAY_CONTAINS_ANY, whose value is a (non-empty) array.
func listFilterNode(path *expr.PathOperand, op string, operand any) (expr.Node, error) {
	// Firestore requires a non-empty array for these operators.
	members, _ := operand.([]any)
	if len(members) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"IN / NOT_IN / ARRAY_CONTAINS_ANY require a non-empty array value")
	}

	switch op {
	case opIn:
		return inNode(path, members), nil
	case opNotIn:
		return notInNode(path, members), nil
	case opArrayContainsAny:
		return arrayContainsNode(path, orContains(path, members)), nil
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported filter op %q", op)
	}
}

// notInNode matches documents whose field is present, non-null, and not equal
// to any member. Firestore excludes absent and null fields from not-in (a bare
// negation would wrongly include them).
func notInNode(path *expr.PathOperand, members []any) expr.Node {
	presentAndNotNull := &expr.Comparison{Op: sqlNotEqual, Left: path, Right: &expr.ValueOperand{Value: nil}}
	return &expr.And{Left: presentAndNotNull, Right: &expr.Not{Child: inNode(path, members)}}
}

// arrayContainsNode gates an array-membership test on the field actually being
// an array, so it never falls back to the substring match that the shared
// Contains node performs on string fields.
func arrayContainsNode(path *expr.PathOperand, membership expr.Node) expr.Node {
	return &expr.And{Left: isArray(path), Right: membership}
}

// isArray is true when path resolves to a list ("L" is the type code
// expr.dynamoType reports for a native []any).
func isArray(path *expr.PathOperand) expr.Node {
	return &expr.AttrType{Path: path, Type: &expr.ValueOperand{Value: "L"}}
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
		return &expr.Comparison{Op: sqlNotEqual, Left: path, Right: &expr.ValueOperand{Value: nil}}, nil
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"unsupported unary op %q (IS_NAN/IS_NOT_NAN are not modeled)", uf.Op)
	}
}

func inNode(path *expr.PathOperand, members []any) expr.Node {
	list := make([]expr.Operand, len(members))
	for i, m := range members {
		list[i] = &expr.ValueOperand{Value: m}
	}

	return &expr.In{Operand: path, List: list}
}

// orContains builds an OR of ARRAY_CONTAINS over each member, for
// ARRAY_CONTAINS_ANY. members is never empty.
func orContains(path *expr.PathOperand, members []any) expr.Node {
	var node expr.Node

	for _, m := range members {
		c := &expr.Contains{Path: path, Operand: &expr.ValueOperand{Value: m}}
		if node == nil {
			node = c
			continue
		}

		node = &expr.Or{Left: node, Right: c}
	}

	return node
}

func fieldPathToOperand(path string) *expr.PathOperand {
	segments := strings.Split(path, ".")

	parts := make([]expr.PathPart, 0, len(segments))
	for _, name := range segments {
		parts = append(parts, expr.PathPart{Name: name})
	}

	return &expr.PathOperand{Parts: parts}
}
