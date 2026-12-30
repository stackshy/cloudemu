package dynamodb

import (
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// Legacy (AttributeUpdates) actions that need the expression grammar.
const (
	actionSet    = "SET"
	actionRemove = "REMOVE"
	actionAdd    = "ADD"
	actionDelete = "DELETE"
)

// prepareUpdate validates an update before it touches the table: the values it
// carries are legal, and no action targets a primary key attribute. It returns
// the input with normalized values.
//
//nolint:gocritic // hugeParam: input mirrors the driver's UpdateItem signature.
func prepareUpdate(cfg driver.TableConfig, input driver.UpdateItemInput) (driver.UpdateItemInput, error) {
	var err error

	if input.Key, err = normalizeItem(input.Key); err != nil {
		return input, err
	}

	if err = validateKeySchema(cfg, input.Key); err != nil {
		return input, err
	}

	if input.ExprValues, err = normalizeExprValues(input.ExprValues); err != nil {
		return input, err
	}

	targets, err := updateTargets(&input)
	if err != nil {
		return input, err
	}

	for _, name := range targets {
		if name == cfg.PartitionKey || (cfg.SortKey != "" && name == cfg.SortKey) {
			return input, errValidation(invalidParameter+
				"Cannot update attribute %s. This attribute is part of the key", name)
		}
	}

	return input, nil
}

// updateTargets returns the top-level attribute names input modifies, after
// normalizing legacy action values.
func updateTargets(input *driver.UpdateItemInput) ([]string, error) {
	if input.UpdateExpression != "" {
		prog, err := expr.ParseUpdate(input.UpdateExpression, input.ExprNames, input.ExprValues)
		if err != nil {
			return nil, err
		}

		return prog.TargetNames(), nil
	}

	actions := slices.Clone(input.Actions)
	names := make([]string, len(actions))

	for i := range actions {
		v, err := normalizeValue(actions[i].Value)
		if err != nil {
			return nil, err
		}

		actions[i].Value = v
		names[i] = actions[i].Field
	}

	input.Actions = actions

	if input.AttributeUpdates != nil {
		if err := expressActions(input); err != nil {
			return nil, err
		}
	}

	return names, nil
}

// expressActions rewrites an AttributeUpdates action list that uses ADD or
// DELETE into the equivalent UpdateExpression, so both forms share one
// implementation.
func expressActions(input *driver.UpdateItemInput) error {
	for _, a := range input.Actions {
		if !slices.Contains([]string{actionSet, actionRemove, actionAdd, actionDelete}, a.Action) {
			return errValidation("unsupported action: %s", a.Action)
		}
	}

	if !slices.ContainsFunc(input.Actions, func(a driver.UpdateAction) bool {
		return a.Action == actionAdd || a.Action == actionDelete
	}) {
		return nil
	}

	clauses := map[string][]string{}
	input.ExprNames = map[string]string{}
	input.ExprValues = map[string]any{}

	for i, a := range input.Actions {
		name, value := "#a"+strconv.Itoa(i), ":a"+strconv.Itoa(i)
		input.ExprNames[name] = a.Field

		term := name

		if a.Action != actionRemove {
			input.ExprValues[value] = a.Value
			term = name + " " + value

			if a.Action == actionSet {
				term = name + " = " + value
			}
		}

		clauses[a.Action] = append(clauses[a.Action], term)
	}

	parts := make([]string, 0, len(clauses))

	for _, verb := range []string{actionSet, actionRemove, actionAdd, actionDelete} {
		if terms := clauses[verb]; len(terms) > 0 {
			parts = append(parts, verb+" "+strings.Join(terms, ", "))
		}
	}

	input.UpdateExpression = strings.Join(parts, " ")
	input.Actions = nil

	return nil
}
