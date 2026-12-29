package aws_test

import (
	"context"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestDynamoDBLegacyRefusals(t *testing.T) {
	str := func(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }
	one := []types.AttributeValue{str("x")}
	key := map[string]types.AttributeValue{"id": str("a")}

	expect := func(name string, e types.ExpectedAttributeValue, joiner types.ConditionalOperator) refusal {
		return refusal{"expected " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := dynamodb.NewFromConfig(cfg).PutItem(ctx, &dynamodb.PutItemInput{
				TableName: aws.String("none"), Item: key, ConditionalOperator: joiner,
				Expected: map[string]types.ExpectedAttributeValue{"n": e},
			})

			return err
		}}
	}
	update := func(name string, in *dynamodb.UpdateItemInput) refusal {
		return refusal{"update " + name, func(ctx context.Context, cfg aws.Config) error {
			in.TableName, in.Key = aws.String("none"), key
			_, err := dynamodb.NewFromConfig(cfg).UpdateItem(ctx, in)

			return err
		}}
	}
	read := func(name string, sel types.Select, projection, index *string) refusal {
		return refusal{"query " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := dynamodb.NewFromConfig(cfg).Query(ctx, &dynamodb.QueryInput{
				TableName: aws.String("none"), Select: sel, ProjectionExpression: projection, IndexName: index,
				KeyConditionExpression: aws.String("id = :id"), ExpressionAttributeValues: map[string]types.AttributeValue{":id": str("a")},
			})

			return err
		}}
	}
	scan := func(name string, sel types.Select, projection *string) refusal {
		return refusal{"scan " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := dynamodb.NewFromConfig(cfg).Scan(ctx, &dynamodb.ScanInput{
				TableName: aws.String("none"), Select: sel, ProjectionExpression: projection,
			})

			return err
		}}
	}
	transact := func(name string, table *string, items int) refusal {
		return refusal{"transaction " + name, func(ctx context.Context, cfg aws.Config) error {
			c := dynamodb.NewFromConfig(cfg)
			_, _ = c.CreateTable(ctx, &dynamodb.CreateTableInput{
				TableName: aws.String("orders"), BillingMode: types.BillingModePayPerRequest,
				KeySchema:            []types.KeySchemaElement{{AttributeName: aws.String("id"), KeyType: types.KeyTypeHash}},
				AttributeDefinitions: []types.AttributeDefinition{{AttributeName: aws.String("id"), AttributeType: types.ScalarAttributeTypeS}},
			})

			ops := slices.Repeat([]types.TransactWriteItem{{Delete: &types.Delete{TableName: table, Key: key}}}, items)
			_, err := c.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: ops})

			return err
		}}
	}
	n := aws.String("n")
	good := types.ExpectedAttributeValue{Value: str("x")}

	checkRefusals(t, "dynamodb", []refusal{
		expect("value and list", types.ExpectedAttributeValue{Value: str("x"), AttributeValueList: one}, ""),
		expect("list without operator", types.ExpectedAttributeValue{AttributeValueList: one}, ""),
		expect("nothing", types.ExpectedAttributeValue{}, ""),
		expect("exists", types.ExpectedAttributeValue{Exists: aws.Bool(true)}, ""),
		expect("missing with value", types.ExpectedAttributeValue{Exists: aws.Bool(false), Value: str("x")}, ""),
		expect("exists and operator", types.ExpectedAttributeValue{Exists: aws.Bool(true), ComparisonOperator: "EQ", Value: str("x")}, ""),
		expect("operator", types.ExpectedAttributeValue{ComparisonOperator: "X", Value: str("x")}, ""),
		expect("no argument", types.ExpectedAttributeValue{ComparisonOperator: "EQ"}, ""),
		expect("empty list", types.ExpectedAttributeValue{ComparisonOperator: "IN", AttributeValueList: []types.AttributeValue{}}, ""),
		expect("arguments", types.ExpectedAttributeValue{ComparisonOperator: "BETWEEN", AttributeValueList: one}, ""),
		expect("argument types", types.ExpectedAttributeValue{
			ComparisonOperator: "IN", AttributeValueList: []types.AttributeValue{str("x"), &types.AttributeValueMemberN{Value: "1"}},
		}, ""),
		expect("joiner", good, "X"), expect("no table", good, "OR"),
		update("action", &dynamodb.UpdateItemInput{AttributeUpdates: map[string]types.AttributeValueUpdate{"n": {Action: "X"}}}),
		update("no value", &dynamodb.UpdateItemInput{AttributeUpdates: map[string]types.AttributeValueUpdate{"n": {Action: "PUT"}}}),
		update("both styles", &dynamodb.UpdateItemInput{
			AttributeUpdates: map[string]types.AttributeValueUpdate{"n": {Action: "X"}}, ConditionExpression: aws.String("n = n"),
		}),
		update("key", &dynamodb.UpdateItemInput{AttributeUpdates: map[string]types.AttributeValueUpdate{"id": {Value: str("b")}}}),
		read("select", "X", nil, nil), read("select nothing", "SPECIFIC_ATTRIBUTES", nil, nil),
		read("select no index", "ALL_PROJECTED_ATTRIBUTES", nil, nil), read("select count and projection", "COUNT", n, nil),
		read("select index no table", "ALL_PROJECTED_ATTRIBUTES", nil, n), read("select no table", "SPECIFIC_ATTRIBUTES", n, nil),
		transact("one item twice", aws.String("orders"), 2), transact("too long", aws.String("orders"), 101),
		transact("no table", aws.String("none"), 2),
		scan("select", "X", nil), scan("select nothing", "SPECIFIC_ATTRIBUTES", nil),
		scan("select no index", "ALL_PROJECTED_ATTRIBUTES", nil), scan("select all and projection", "ALL_ATTRIBUTES", n),
	})
}
