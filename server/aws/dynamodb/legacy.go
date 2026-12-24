package dynamodb

// Translation of the legacy (pre-expression) write parameters AttributeUpdates,
// Expected and ConditionalOperator into driver update actions and conditions.

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

const invalidParameterPrefix = "One or more parameter values were invalid: "

// Legacy AttributeUpdates actions and Expected comparison operators.
const (
	actionPut    = "PUT"
	actionAdd    = "ADD"
	actionDelete = "DELETE"

	compareEQ      = "EQ"
	compareNULL    = "NULL"
	compareNotNULL = "NOT_NULL"
	compareIN      = "IN"
	compareBetween = "BETWEEN"
)

// expectedTemplates maps each single-argument or no-argument comparison operator
// to its condition expression; "#" stands for the attribute and ":" for the
// argument. NE also holds when the attribute is missing.
//
//nolint:gochecknoglobals // read-only lookup table
var expectedTemplates = map[string]string{
	compareEQ:      "# = :",
	"NE":           "attribute_not_exists(#) OR # <> :",
	"LE":           "# <= :",
	"LT":           "# < :",
	"GE":           "# >= :",
	"GT":           "# > :",
	compareNULL:    "attribute_not_exists(#)",
	compareNotNULL: "attribute_exists(#)",
	"CONTAINS":     "contains(#, :)",
	"NOT_CONTAINS": "NOT contains(#, :)",
	"BEGINS_WITH":  "begins_with(#, :)",
}

// attributeUpdate is one entry of UpdateItem's legacy AttributeUpdates map.
type attributeUpdate struct {
	Action string `json:"Action"`
	Value  any    `json:"Value"`
}

// expectedAttribute is one entry of the legacy Expected map.
type expectedAttribute struct {
	Value              any    `json:"Value"`
	Exists             *bool  `json:"Exists"`
	ComparisonOperator string `json:"ComparisonOperator"`
	AttributeValueList []any  `json:"AttributeValueList"`
}

// legacyExpected is the legacy conditional part of a write request.
type legacyExpected struct {
	Expected            map[string]expectedAttribute `json:"Expected"`
	ConditionalOperator string                       `json:"ConditionalOperator"`
}

func invalidRequest(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

func enumError(value, path, set string) error {
	return invalidRequest("1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: "+
		"Member must satisfy enum value set: [%s]", value, path, set)
}

// checkParameterMix rejects a request using both the expression and the legacy
// parameter styles. Each map entry is a parameter name and whether it was sent.
func checkParameterMix(updates, expected, updateExpr, conditionExpr bool) error {
	legacy := presentNames([]string{"AttributeUpdates", "Expected"}, updates, expected)
	modern := presentNames([]string{"UpdateExpression", "ConditionExpression"}, updateExpr, conditionExpr)

	if legacy == "" || modern == "" {
		return nil
	}

	return invalidRequest("Can not use both expression and non-expression parameters in the same request: "+
		"Non-expression parameters: {%s} Expression parameters: {%s}", legacy, modern)
}

func presentNames(names []string, present ...bool) string {
	var out []string

	for i, name := range names {
		if present[i] {
			out = append(out, name)
		}
	}

	return strings.Join(out, ", ")
}

// legacyActions translates AttributeUpdates into driver update actions: PUT (the
// default) sets, DELETE without a value removes, DELETE with a set value and ADD
// keep their names.
func legacyActions(updates map[string]attributeUpdate) ([]dbdriver.UpdateAction, error) {
	actions := make([]dbdriver.UpdateAction, 0, len(updates))

	for _, field := range slices.Sorted(maps.Keys(updates)) {
		action, err := legacyAction(field, updates[field])
		if err != nil {
			return nil, err
		}

		actions = append(actions, action)
	}

	return actions, nil
}

func legacyAction(field string, u attributeUpdate) (dbdriver.UpdateAction, error) {
	a := dbdriver.UpdateAction{Action: u.Action, Field: field}

	switch u.Action {
	case "", actionPut:
		a.Action = "SET"
	case actionAdd, actionDelete:
	default:
		return a, enumError(u.Action, "attributeUpdates."+field+".member.action", "ADD, DELETE, PUT")
	}

	if u.Value != nil {
		a.Value = dbdriver.UnmarshalAttributeValue(u.Value)
		return a, nil
	}

	if u.Action != actionDelete {
		return a, invalidRequest(invalidParameterPrefix + "Only DELETE action is allowed when no attribute value is specified")
	}

	a.Action = "REMOVE"

	return a, nil
}

// condition translates Expected into a condition expression, so it is evaluated
// atomically with the write like any ConditionExpression.
func (l *legacyExpected) condition() (dbdriver.Condition, error) {
	joiner := " AND "

	switch l.ConditionalOperator {
	case "", "AND":
	case "OR":
		joiner = " OR "
	default:
		return dbdriver.Condition{}, enumError(l.ConditionalOperator, "conditionalOperator", "OR, AND")
	}

	cond := dbdriver.Condition{Names: map[string]string{}, Values: map[string]any{}, Legacy: true}
	terms := make([]string, 0, len(l.Expected))

	for i, name := range slices.Sorted(maps.Keys(l.Expected)) {
		attr := l.Expected[name]

		operator, args, err := attr.comparison(name)
		if err != nil {
			return dbdriver.Condition{}, err
		}

		alias := "#e" + strconv.Itoa(i)
		cond.Names[alias] = name
		placeholders := make([]string, len(args))

		for j, arg := range args {
			placeholders[j] = ":e" + strconv.Itoa(i) + "_" + strconv.Itoa(j)
			cond.Values[placeholders[j]] = arg
		}

		terms = append(terms, "("+expectedTerm(operator, alias, placeholders)+")")
	}

	cond.Expression = strings.Join(terms, joiner)

	return cond, nil
}

func expectedTerm(operator, alias string, args []string) string {
	switch operator {
	case compareIN:
		return alias + " IN (" + strings.Join(args, ", ") + ")"
	case compareBetween:
		return alias + " BETWEEN " + args[0] + " AND " + args[1]
	}

	term := strings.ReplaceAll(expectedTemplates[operator], "#", alias)
	if len(args) > 0 {
		term = strings.ReplaceAll(term, ":", args[0])
	}

	return term
}

// comparison validates one Expected entry and reduces it, in both its
// Value/Exists and ComparisonOperator forms, to an operator and its arguments.
func (e *expectedAttribute) comparison(name string) (operator string, args []any, err error) {
	if e.Value != nil && e.AttributeValueList != nil {
		return "", nil, invalidRequest(invalidParameterPrefix+
			"Value and AttributeValueList cannot be used together for Attribute: %s", name)
	}

	raw := e.AttributeValueList
	if e.Value != nil {
		raw = []any{e.Value}
	}

	args = make([]any, len(raw))
	for i := range raw {
		args[i] = dbdriver.UnmarshalAttributeValue(raw[i])
	}

	if e.ComparisonOperator == "" {
		operator, err = e.existsOperator(name)
		return operator, args, err
	}

	return e.ComparisonOperator, args, e.checkOperator(name, args)
}

func (e *expectedAttribute) existsOperator(name string) (string, error) {
	if e.AttributeValueList != nil {
		return "", invalidRequest(invalidParameterPrefix+
			"AttributeValueList can only be used with a ComparisonOperator for Attribute: %s", name)
	}

	mustExist := e.Exists == nil || *e.Exists

	switch {
	case mustExist && e.Value == nil:
		exists := "null"
		if e.Exists != nil {
			exists = "true"
		}

		return "", invalidRequest(invalidParameterPrefix+"Value must be provided when Exists is %s for Attribute: %s",
			exists, name)
	case mustExist:
		return compareEQ, nil
	case e.Value != nil:
		return "", invalidRequest(invalidParameterPrefix+"Value cannot be used when Exists is false for Attribute: %s", name)
	default:
		return compareNULL, nil
	}
}

func (e *expectedAttribute) checkOperator(name string, args []any) error {
	if e.Exists != nil {
		return invalidRequest(invalidParameterPrefix+
			"Exists and ComparisonOperator cannot be used together for Attribute: %s", name)
	}

	low, high := 1, 1

	switch e.ComparisonOperator {
	case compareNULL, compareNotNULL:
		low, high = 0, 0
	case compareBetween:
		low, high = 2, 2
	case compareIN:
		high = len(args)
	default:
		if _, known := expectedTemplates[e.ComparisonOperator]; !known {
			return enumError(e.ComparisonOperator, "expected."+name+".member.comparisonOperator",
				"IN, NULL, BETWEEN, LT, NOT_CONTAINS, EQ, GT, NOT_NULL, NE, LE, BEGINS_WITH, GE, CONTAINS")
		}
	}

	return checkArguments(name, e.ComparisonOperator, args, low, high)
}

func checkArguments(name, operator string, args []any, low, high int) error {
	if len(args) == 0 && low > 0 {
		return invalidRequest(invalidParameterPrefix+
			"Value or AttributeValueList must be used with ComparisonOperator: %s for Attribute: %s", operator, name)
	}

	if len(args) < low || len(args) > high {
		return invalidRequest(invalidParameterPrefix+"Invalid number of argument(s) for the %s ComparisonOperator", operator)
	}

	for _, arg := range args {
		if expr.TypeCode(arg) != expr.TypeCode(args[0]) {
			return invalidRequest(invalidParameterPrefix + "AttributeValues inside AttributeValueList must be of same type")
		}
	}

	return nil
}
