package dynamodb

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// actionPut is the default AttributeUpdates action.
const actionPut = "PUT"

// Expected comparison operators.
const (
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

func enumError(value, path, set string) error {
	return errValidation("1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: "+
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

	return errValidation("Can not use both expression and non-expression parameters in the same request: "+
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

// expressAttributeUpdates turns the legacy AttributeUpdates parameter of an
// update into update actions.
func expressAttributeUpdates(input *driver.UpdateItemInput, cond *driver.Condition) error {
	if err := checkParameterMix(input.AttributeUpdates != nil, cond.Expected != nil,
		input.UpdateExpression != "", cond.Expression != ""); err != nil {
		return err
	}

	if input.AttributeUpdates == nil {
		return nil
	}

	actions, err := legacyActions(input.AttributeUpdates)
	input.Actions = actions

	return err
}

// legacyActions translates AttributeUpdates into driver update actions: PUT (the
// default) sets, DELETE without a value removes, DELETE with a set value and ADD
// keep their names.
func legacyActions(updates map[string]driver.AttributeUpdate) ([]driver.UpdateAction, error) {
	actions := make([]driver.UpdateAction, 0, len(updates))

	for _, field := range slices.Sorted(maps.Keys(updates)) {
		action, err := legacyAction(field, updates[field])
		if err != nil {
			return nil, err
		}

		actions = append(actions, action)
	}

	return actions, nil
}

func legacyAction(field string, u driver.AttributeUpdate) (driver.UpdateAction, error) {
	a := driver.UpdateAction{Action: u.Action, Field: field}

	switch u.Action {
	case "", actionPut:
		a.Action = actionSet
	case actionAdd, actionDelete:
	default:
		return a, enumError(u.Action, "attributeUpdates."+field+".member.action", "ADD, DELETE, PUT")
	}

	if u.Value.Set {
		a.Value = u.Value.Value
		return a, nil
	}

	if u.Action != actionDelete {
		return a, errValidation(invalidParameter + "Only DELETE action is allowed when no attribute value is specified")
	}

	a.Action = actionRemove

	return a, nil
}

// expressExpected translates Expected into a condition expression, so it is
// evaluated atomically with the write like any ConditionExpression.
func expressExpected(cond *driver.Condition) error {
	joiner := " AND "

	switch cond.ConditionalOperator {
	case "", "AND":
	case "OR":
		joiner = " OR "
	default:
		return enumError(cond.ConditionalOperator, "conditionalOperator", "OR, AND")
	}

	cond.Names, cond.Values = map[string]string{}, map[string]any{}
	terms := make([]string, 0, len(cond.Expected))

	for i, name := range slices.Sorted(maps.Keys(cond.Expected)) {
		attr := cond.Expected[name]

		operator, args, err := expectedComparison(&attr, name)
		if err != nil {
			return err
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

	return nil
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

// expectedComparison validates one Expected entry and reduces it, in both its
// Value/Exists and ComparisonOperator forms, to an operator and its arguments.
func expectedComparison(e *driver.ExpectedAttribute, name string) (operator string, args []any, err error) {
	if e.Value.Set && e.Values != nil {
		return "", nil, errValidation(invalidParameter+
			"Value and AttributeValueList cannot be used together for Attribute: %s", name)
	}

	args = e.Values
	if e.Value.Set {
		args = []any{e.Value.Value}
	}

	if e.ComparisonOperator == "" {
		operator, err = existsOperator(e, name)
		return operator, args, err
	}

	return e.ComparisonOperator, args, checkOperator(e, name, args)
}

func existsOperator(e *driver.ExpectedAttribute, name string) (string, error) {
	if e.Values != nil {
		return "", errValidation(invalidParameter+
			"AttributeValueList can only be used with a ComparisonOperator for Attribute: %s", name)
	}

	mustExist := e.Exists == nil || *e.Exists

	switch {
	case mustExist && !e.Value.Set:
		exists := "null"
		if e.Exists != nil {
			exists = "true"
		}

		return "", errValidation(invalidParameter+"Value must be provided when Exists is %s for Attribute: %s",
			exists, name)
	case mustExist:
		return compareEQ, nil
	case e.Value.Set:
		return "", errValidation(invalidParameter+"Value cannot be used when Exists is false for Attribute: %s", name)
	default:
		return compareNULL, nil
	}
}

func checkOperator(e *driver.ExpectedAttribute, name string, args []any) error {
	if e.Exists != nil {
		return errValidation(invalidParameter+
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
		return errValidation(invalidParameter+
			"Value or AttributeValueList must be used with ComparisonOperator: %s for Attribute: %s", operator, name)
	}

	if len(args) < low || len(args) > high {
		return errValidation(invalidParameter+"Invalid number of argument(s) for the %s ComparisonOperator", operator)
	}

	for _, arg := range args {
		if expr.TypeCode(arg) != expr.TypeCode(args[0]) {
			return errValidation(invalidParameter + "AttributeValues inside AttributeValueList must be of same type")
		}
	}

	return nil
}
