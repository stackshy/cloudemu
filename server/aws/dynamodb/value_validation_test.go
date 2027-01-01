// value_validation_test.go: real aws-sdk-go-v2 checks that invalid numbers and
// sets are rejected on every write path, that primary key attributes cannot be
// updated, and that size() counts set elements.
package dynamodb_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type attrs = map[string]ddbtypes.AttributeValue

func ssAttr(v ...string) ddbtypes.AttributeValue {
	return &ddbtypes.AttributeValueMemberSS{Value: v}
}

func requireValidation(t *testing.T, err error, message string) {
	t.Helper()

	var apiErr smithy.APIError

	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "ValidationException", apiErr.ErrorCode())
	assert.Equal(t, message, apiErr.ErrorMessage())
}

func TestInvalidValuesRejected(t *testing.T) {
	const prefix = "One or more parameter values were invalid: "

	ctx := context.Background()
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "")

	cases := []struct {
		name  string
		value ddbtypes.AttributeValue
		want  string
	}{
		{"not a number", nAttr("abc"), "The parameter cannot be converted to a numeric value: abc"},
		{"too precise", nAttr(strings.Repeat("1", 39)), "Attempting to store more than 38 significant digits in a Number"},
		{"overflow", nAttr("1E126"), "Number overflow. Attempting to store a number with magnitude larger than supported range"},
		{"underflow", nAttr("1E-131"), "Number underflow. Attempting to store a number with magnitude smaller than supported range"},
		{"empty string set", ssAttr(), prefix + "An string set  may not be empty"},
		{"empty number set", nsAttr(), prefix + "An number set  may not be empty"},
		{"empty binary set", &ddbtypes.AttributeValueMemberBS{Value: [][]byte{}}, prefix + "Binary sets should not be empty"},
		{"duplicate strings", ssAttr("a", "a"), prefix + "Input collection [a, a] contains duplicates."},
		{"duplicate numbers", nsAttr("1", "1.0"), "Input collection contains duplicates"},
		{"duplicate binaries", &ddbtypes.AttributeValueMemberBS{Value: [][]byte{[]byte("b"), []byte("b")}},
			prefix + "Input collection [Yg==, Yg==]of type BS contains duplicates."},
		{"nested", &ddbtypes.AttributeValueMemberL{Value: []ddbtypes.AttributeValue{nAttr("x")}},
			"The parameter cannot be converted to a numeric value: x"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := attrs{"id": sAttr("k"), "v": tc.value}
			key := attrs{"id": sAttr("k")}
			values := attrs{":v": tc.value}
			wrapped := "ExpressionAttributeValues contains invalid value: " + tc.want + " for key :v"

			_, err := client.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String("vtab"), Item: item})
			requireValidation(t, err, tc.want)

			_, err = client.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{RequestItems: map[string][]ddbtypes.WriteRequest{
				"vtab": {
					{PutRequest: &ddbtypes.PutRequest{Item: attrs{"id": sAttr("good")}}},
					{PutRequest: &ddbtypes.PutRequest{Item: item}},
				},
			}})
			requireValidation(t, err, tc.want)

			_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []ddbtypes.TransactWriteItem{
				{Put: &ddbtypes.Put{TableName: aws.String("vtab"), Item: item}},
			}})
			requireValidation(t, err, tc.want)

			for _, expression := range []string{"SET a = :v", "ADD a :v", "DELETE a :v"} {
				_, err = client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
					TableName: aws.String("vtab"), Key: key,
					UpdateExpression: aws.String(expression), ExpressionAttributeValues: values,
				})
				requireValidation(t, err, wrapped)
			}

			_, err = client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
				TableName: aws.String("vtab"), Key: key,
				ConditionExpression: aws.String("a = :v"), ExpressionAttributeValues: values,
			})
			requireValidation(t, err, wrapped)

			_, err = client.Scan(ctx, &dynamodb.ScanInput{
				TableName: aws.String("vtab"), FilterExpression: aws.String("a = :v"), ExpressionAttributeValues: values,
			})
			requireValidation(t, err, wrapped)

			out, err := client.Scan(ctx, &dynamodb.ScanInput{TableName: aws.String("vtab")})
			require.NoError(t, err)
			assert.Zero(t, out.Count, "a rejected request must write nothing")
		})
	}
}

func TestNumbersReturnedNormalized(t *testing.T) {
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "")

	for in, want := range map[string]string{
		"007.500": "7.5",
		"-0":      "0",
		"+1.5e2":  "150",
		".5":      "0.5",
		"1E-130":  "0." + strings.Repeat("0", 129) + "1",
		"9.9999999999999999999999999999999999999E+125": strings.Repeat("9", 38) + strings.Repeat("0", 88),
	} {
		suiteDDBPut(t, client, "vtab", attrs{"id": sAttr(in), "n": nAttr(in)})

		got := suiteDDBGet(t, client, "vtab", attrs{"id": sAttr(in)})
		assert.Equal(t, want, attrN(t, got.Item, "n"), in)
	}
}

func TestUpdateKeyAttributeRejected(t *testing.T) {
	ctx := context.Background()
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "sk")

	key := attrs{"id": sAttr("a"), "sk": sAttr("1")}
	suiteDDBPut(t, client, "vtab", attrs{"id": sAttr("a"), "sk": sAttr("1"), "n": nAttr("1")})

	message := func(name string) string {
		return "One or more parameter values were invalid: Cannot update attribute " + name +
			". This attribute is part of the key"
	}

	for expression, name := range map[string]string{
		"SET id = :v": "id", "SET sk = :v": "sk", "SET n = :v, id = :v": "id",
		"REMOVE id": "id", "ADD sk :v": "sk", "DELETE id :v": "id",
	} {
		values := attrs{":v": ssAttr("b")}
		if strings.HasPrefix(expression, "REMOVE") {
			values = nil
		}

		_, err := client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String("vtab"), Key: key,
			UpdateExpression: aws.String(expression), ExpressionAttributeValues: values,
		})
		requireValidation(t, err, message(name))

		_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []ddbtypes.TransactWriteItem{
			{Update: &ddbtypes.Update{
				TableName: aws.String("vtab"), Key: key,
				UpdateExpression: aws.String(expression), ExpressionAttributeValues: values,
			}},
		}})
		requireValidation(t, err, message(name))
	}

	_, err := client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String("vtab"), Key: key,
		AttributeUpdates: map[string]ddbtypes.AttributeValueUpdate{"id": {Value: sAttr("b")}},
	})
	requireValidation(t, err, message("id"))

	got := suiteDDBGet(t, client, "vtab", key)
	assert.Equal(t, "1", attrN(t, got.Item, "n"), "a rejected update must leave the item unchanged")
}

func TestLegacyAttributeUpdates(t *testing.T) {
	ctx := context.Background()
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "")
	suiteDDBPut(t, client, "vtab", attrs{"id": sAttr("a"), "n": nAttr("1"), "old": sAttr("x"), "s": ssAttr("a", "b")})

	_, err := client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String("vtab"), Key: attrs{"id": sAttr("a")},
		AttributeUpdates: map[string]ddbtypes.AttributeValueUpdate{
			"n":    {Action: ddbtypes.AttributeActionAdd, Value: nAttr("2")},
			"old":  {Action: ddbtypes.AttributeActionDelete},
			"s":    {Action: ddbtypes.AttributeActionDelete, Value: ssAttr("a")},
			"name": {Value: sAttr("new")},
		},
	})
	require.NoError(t, err)

	got := suiteDDBGet(t, client, "vtab", attrs{"id": sAttr("a")})
	assert.Equal(t, "3", attrN(t, got.Item, "n"))
	assert.NotContains(t, got.Item, "old")
	assert.Equal(t, ssAttr("b"), got.Item["s"])
	assert.Equal(t, sAttr("new"), got.Item["name"])
}

func TestSizeOfSets(t *testing.T) {
	ctx := context.Background()
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "")
	suiteDDBPut(t, client, "vtab", attrs{
		"id": sAttr("a"), "ss": ssAttr("x", "y"), "ns": nsAttr("1", "2"),
		"bs": &ddbtypes.AttributeValueMemberBS{Value: [][]byte{[]byte("x"), []byte("y")}},
	})

	two := attrs{":n": nAttr("2")}

	for _, name := range []string{"ss", "ns", "bs"} {
		expression := aws.String("size(" + name + ") = :n")

		scan, err := client.Scan(ctx, &dynamodb.ScanInput{
			TableName: aws.String("vtab"), FilterExpression: expression, ExpressionAttributeValues: two,
		})
		require.NoError(t, err)
		assert.EqualValues(t, 1, scan.Count, name)

		query, err := client.Query(ctx, &dynamodb.QueryInput{
			TableName: aws.String("vtab"), KeyConditionExpression: aws.String("id = :id"), FilterExpression: expression,
			ExpressionAttributeValues: attrs{":id": sAttr("a"), ":n": nAttr("2")},
		})
		require.NoError(t, err)
		assert.EqualValues(t, 1, query.Count, name)

		_, err = client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String("vtab"), Key: attrs{"id": sAttr("a")}, UpdateExpression: aws.String("SET ok = :n"),
			ConditionExpression: expression, ExpressionAttributeValues: two,
		})
		require.NoError(t, err, name)
	}
}

func TestLegacyExpected(t *testing.T) {
	ctx := context.Background()
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "")
	key := attrs{"id": sAttr("a")}
	suiteDDBPut(t, client, "vtab", attrs{"id": sAttr("a"), "n": nAttr("2"), "s": sAttr("hello")})

	type expected = map[string]ddbtypes.ExpectedAttributeValue

	compare := func(op ddbtypes.ComparisonOperator, args ...ddbtypes.AttributeValue) ddbtypes.ExpectedAttributeValue {
		return ddbtypes.ExpectedAttributeValue{ComparisonOperator: op, AttributeValueList: args}
	}
	update := func(e expected, operator ddbtypes.ConditionalOperator) error {
		_, err := client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String("vtab"), Key: key, Expected: e, ConditionalOperator: operator,
			AttributeUpdates: map[string]ddbtypes.AttributeValueUpdate{"touched": {Value: nAttr("1")}},
		})

		return err
	}
	failed := func(t *testing.T, err error) {
		t.Helper()

		var ccf *ddbtypes.ConditionalCheckFailedException

		require.ErrorAs(t, err, &ccf)
	}

	passing := []expected{
		{"n": {Value: nAttr("2.0")}},
		{"n": {Exists: aws.Bool(true), Value: nAttr("2")}},
		{"missing": {Exists: aws.Bool(false)}},
		{"missing": compare("NE", nAttr("1"))},
		{"missing": compare("NOT_CONTAINS", sAttr("x"))},
		{"missing": compare("NULL")},
		{"n": compare("NOT_NULL")},
		{"n": compare("LE", nAttr("2"))},
		{"n": compare("LT", nAttr("3"))},
		{"n": compare("GE", nAttr("2"))},
		{"n": compare("GT", nAttr("1"))},
		{"n": compare("IN", nAttr("1"), nAttr("2"))},
		{"n": compare("BETWEEN", nAttr("1"), nAttr("3"))},
		{"s": compare("CONTAINS", sAttr("ell"))},
		{"s": compare("BEGINS_WITH", sAttr("he"))},
	}
	for _, e := range passing {
		require.NoError(t, update(e, ""), "%v", e)
	}

	wrong := expected{"n": {Value: nAttr("12345")}}
	failed(t, update(wrong, ""))
	failed(t, update(expected{"missing": {Value: nAttr("1")}}, ""))
	failed(t, update(expected{"n": compare("EQ", nAttr("9")), "s": compare("EQ", sAttr("hello"))}, "AND"))
	require.NoError(t, update(expected{"n": compare("EQ", nAttr("9")), "s": compare("EQ", sAttr("hello"))}, "OR"))

	_, err := client.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String("vtab"), Item: key, Expected: wrong})
	failed(t, err)

	_, err = client.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String("vtab"), Key: key, Expected: wrong})
	failed(t, err)

	got := suiteDDBGet(t, client, "vtab", key)
	assert.Equal(t, "2", attrN(t, got.Item, "n"), "failed conditions must not write")

	requireValidation(t, update(expected{"n": {Exists: aws.Bool(true)}}, ""),
		"One or more parameter values were invalid: Value must be provided when Exists is true for Attribute: n")
	requireValidation(t, update(expected{"n": compare("BETWEEN", nAttr("1"))}, ""),
		"One or more parameter values were invalid: Invalid number of argument(s) for the BETWEEN ComparisonOperator")
	requireValidation(t, update(expected{"n": {Value: nAttr("abc")}}, ""),
		"The parameter cannot be converted to a numeric value: abc")
}

func TestLegacyParameterValidation(t *testing.T) {
	ctx := context.Background()
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "")
	key := attrs{"id": sAttr("a")}
	suiteDDBPut(t, client, "vtab", attrs{"id": sAttr("a"), "n": nAttr("2")})

	mix := func(legacy, modern string) string {
		return "Can not use both expression and non-expression parameters in the same request: " +
			"Non-expression parameters: {" + legacy + "} Expression parameters: {" + modern + "}"
	}
	expected := map[string]ddbtypes.ExpectedAttributeValue{"n": {Value: nAttr("2")}}
	updates := func(action ddbtypes.AttributeAction, v ddbtypes.AttributeValue) map[string]ddbtypes.AttributeValueUpdate {
		return map[string]ddbtypes.AttributeValueUpdate{"n": {Action: action, Value: v}}
	}
	missing := "One or more parameter values were invalid: Only DELETE action is allowed when no attribute value is specified"

	for _, tc := range []struct {
		input dynamodb.UpdateItemInput
		want  string
	}{
		{dynamodb.UpdateItemInput{AttributeUpdates: updates("PUT", nil)}, missing},
		{dynamodb.UpdateItemInput{AttributeUpdates: updates("ADD", nil)}, missing},
		{dynamodb.UpdateItemInput{AttributeUpdates: updates("", nil)}, missing},
		{dynamodb.UpdateItemInput{AttributeUpdates: updates("REMOVE", nil)},
			"1 validation error detected: Value 'REMOVE' at 'attributeUpdates.n.member.action' failed to satisfy constraint: " +
				"Member must satisfy enum value set: [ADD, DELETE, PUT]"},
		{dynamodb.UpdateItemInput{AttributeUpdates: updates("PUT", nAttr("9")), ConditionExpression: aws.String("n = n")},
			mix("AttributeUpdates", "ConditionExpression")},
		{dynamodb.UpdateItemInput{Expected: expected, UpdateExpression: aws.String("REMOVE n")},
			mix("Expected", "UpdateExpression")},
	} {
		tc.input.TableName, tc.input.Key = aws.String("vtab"), key

		_, err := client.UpdateItem(ctx, &tc.input)
		requireValidation(t, err, tc.want)
	}

	_, err := client.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String("vtab"), Item: key, Expected: expected, ConditionExpression: aws.String("n = n"),
	})
	requireValidation(t, err, mix("Expected", "ConditionExpression"))

	got := suiteDDBGet(t, client, "vtab", key)
	assert.Equal(t, "2", attrN(t, got.Item, "n"))
}

func TestLargeExponentNumbersDoNotExceedItemSize(t *testing.T) {
	client, _ := newSuiteDDBEnv(t)
	suiteDDBCreateTable(t, client, "vtab", "id", "")

	list := make([]ddbtypes.AttributeValue, 3999)
	for i := range list {
		list[i] = nAttr(strconv.Itoa(i+1) + "E120")
	}

	suiteDDBPut(t, client, "vtab", attrs{"id": sAttr("a"), "l": &ddbtypes.AttributeValueMemberL{Value: list}})
}
