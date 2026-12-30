package dynamodb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

func TestLegacyParameterRules(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if err := m.CreateTable(ctx, driver.TableConfig{Name: "tab", PartitionKey: "id"}); err != nil {
		t.Fatal(err)
	}

	no, yes := false, true
	one := driver.LegacyValue{Value: "x", Set: true}
	key := map[string]any{"id": "a"}

	put := func(attr driver.ExpectedAttribute) func() error {
		return func() error {
			_, err := m.PutItemConditional(ctx, "tab", key, driver.Condition{Expected: map[string]driver.ExpectedAttribute{"n": attr}})

			return err
		}
	}
	update := func(u driver.AttributeUpdate, cond driver.Condition) func() error {
		return func() error {
			_, _, err := m.UpdateItemConditional(ctx, driver.UpdateItemInput{
				Table: "tab", Key: key, AttributeUpdates: map[string]driver.AttributeUpdate{"n": u},
			}, cond)

			return err
		}
	}

	const (
		invalid = "One or more parameter values were invalid: "
		enum    = "1 validation error detected: Value 'X' at '"
	)

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "value and list", Message: invalid + "Value and AttributeValueList cannot be used together for Attribute: n",
			Call: put(driver.ExpectedAttribute{Value: one, Values: []any{"x"}})},
		{Name: "list without operator", Message: invalid + "AttributeValueList can only be used with a ComparisonOperator for Attribute: n",
			Call: put(driver.ExpectedAttribute{Values: []any{"x"}})},
		{Name: "no value", Message: invalid + "Value must be provided when Exists is null for Attribute: n",
			Call: put(driver.ExpectedAttribute{})},
		{Name: "exists without value", Message: invalid + "Value must be provided when Exists is true for Attribute: n",
			Call: put(driver.ExpectedAttribute{Exists: &yes})},
		{Name: "missing with value", Message: invalid + "Value cannot be used when Exists is false for Attribute: n",
			Call: put(driver.ExpectedAttribute{Exists: &no, Value: one})},
		{Name: "exists and operator", Message: invalid + "Exists and ComparisonOperator cannot be used together for Attribute: n",
			Call: put(driver.ExpectedAttribute{Exists: &yes, ComparisonOperator: "EQ", Value: one})},
		{Name: "operator", Message: enum + "expected.n.member.comparisonOperator' failed to satisfy constraint: Member must satisfy enum value set: " +
			"[IN, NULL, BETWEEN, LT, NOT_CONTAINS, EQ, GT, NOT_NULL, NE, LE, BEGINS_WITH, GE, CONTAINS]",
			Call: put(driver.ExpectedAttribute{ComparisonOperator: "X", Value: one})},
		{Name: "operator without value", Message: invalid + "Value or AttributeValueList must be used with ComparisonOperator: EQ for Attribute: n",
			Call: put(driver.ExpectedAttribute{ComparisonOperator: "EQ"})},
		{Name: "too many values", Message: invalid + "Invalid number of argument(s) for the EQ ComparisonOperator",
			Call: put(driver.ExpectedAttribute{ComparisonOperator: "EQ", Values: []any{"x", "y"}})},
		{Name: "mixed types", Message: invalid + "AttributeValues inside AttributeValueList must be of same type",
			Call: put(driver.ExpectedAttribute{ComparisonOperator: "IN", Values: []any{"x", expr.Number("1")}})},
		{Name: "joiner", Message: enum + "conditionalOperator' failed to satisfy constraint: Member must satisfy enum value set: [OR, AND]",
			Call: func() error {
				_, err := m.DeleteItemConditional(ctx, "tab", key, driver.Condition{
					Expected: map[string]driver.ExpectedAttribute{}, ConditionalOperator: "X",
				})

				return err
			}},
		{Name: "action", Message: enum + "attributeUpdates.n.member.action' failed to satisfy constraint: Member must satisfy enum value set: " +
			"[ADD, DELETE, PUT]", Call: update(driver.AttributeUpdate{Action: "X", Value: one}, driver.Condition{})},
		{Name: "put without value", Message: invalid + "Only DELETE action is allowed when no attribute value is specified",
			Call: update(driver.AttributeUpdate{Action: "PUT"}, driver.Condition{})},
		{Name: "both styles", Message: "Can not use both expression and non-expression parameters in the same request: " +
			"Non-expression parameters: {AttributeUpdates} Expression parameters: {ConditionExpression}",
			Call: update(driver.AttributeUpdate{Value: one}, driver.Condition{Expression: "attribute_exists(id)"})},
	})
}

// TestExpectedNullValue tells a NULL value from none: the write needs the
// attribute to be NULL.
func TestExpectedNullValue(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if err := m.CreateTable(ctx, driver.TableConfig{Name: "tab", PartitionKey: "id"}); err != nil {
		t.Fatal(err)
	}

	if err := m.PutItem(ctx, "tab", map[string]any{"id": "a", "n": nil}); err != nil {
		t.Fatal(err)
	}

	_, err := m.PutItemConditional(ctx, "tab", map[string]any{"id": "a"}, driver.Condition{
		Expected: map[string]driver.ExpectedAttribute{"n": {Value: driver.LegacyValue{Set: true}}},
	})
	if err != nil {
		t.Errorf("err = %v, want the write to pass", err)
	}
}
