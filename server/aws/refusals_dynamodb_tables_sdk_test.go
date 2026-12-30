package aws_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodbstreams"
)

func TestDynamoDBTableRefusals(t *testing.T) {
	hash := func(n string) []types.KeySchemaElement {
		return []types.KeySchemaElement{{AttributeName: aws.String(n), KeyType: types.KeyTypeHash}}
	}
	attrs := func(names ...string) (out []types.AttributeDefinition) {
		for _, n := range names {
			out = append(out, types.AttributeDefinition{AttributeName: aws.String(n), AttributeType: types.ScalarAttributeTypeS})
		}

		return out
	}
	units := func(read, write int64) *types.ProvisionedThroughput {
		return &types.ProvisionedThroughput{ReadCapacityUnits: aws.Int64(read), WriteCapacityUnits: aws.Int64(write)}
	}
	gsi := func(attr string, pt *types.ProvisionedThroughput) []types.GlobalSecondaryIndex {
		return []types.GlobalSecondaryIndex{{
			IndexName: aws.String("by-x"), KeySchema: hash(attr), ProvisionedThroughput: pt,
			Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
		}}
	}
	create := func(name, table string, edit func(*dynamodb.CreateTableInput)) refusal {
		return refusal{"create table " + name, func(ctx context.Context, cfg aws.Config) error {
			in := &dynamodb.CreateTableInput{
				TableName: aws.String(table), KeySchema: hash("id"), AttributeDefinitions: attrs("id"), BillingMode: types.BillingModePayPerRequest,
			}
			if edit != nil {
				edit(in)
			}

			_, err := dynamodb.NewFromConfig(cfg).CreateTable(ctx, in)

			return err
		}}
	}
	update := func(name, table string, in *dynamodb.UpdateTableInput) refusal {
		return refusal{"update table " + name, func(ctx context.Context, cfg aws.Config) error {
			c := dynamodb.NewFromConfig(cfg)
			_, _ = c.CreateTable(ctx, &dynamodb.CreateTableInput{
				TableName: aws.String("fixed"), KeySchema: hash("id"), AttributeDefinitions: attrs("id"), ProvisionedThroughput: units(1, 1),
			})
			_, _ = c.CreateTable(ctx, &dynamodb.CreateTableInput{
				TableName: aws.String("demand"), KeySchema: hash("id"), AttributeDefinitions: attrs("id", "x"),
				BillingMode: types.BillingModePayPerRequest, GlobalSecondaryIndexes: gsi("x", nil),
			})
			in.TableName = aws.String(table)
			_, err := c.UpdateTable(ctx, in)

			return err
		}}
	}
	add := func(pt *types.ProvisionedThroughput, defined ...string) *dynamodb.UpdateTableInput {
		return &dynamodb.UpdateTableInput{
			AttributeDefinitions: attrs(defined...),
			GlobalSecondaryIndexUpdates: []types.GlobalSecondaryIndexUpdate{{Create: &types.CreateGlobalSecondaryIndexAction{
				IndexName: aws.String("by-x"), KeySchema: hash("x"), ProvisionedThroughput: pt,
				Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
			}}},
		}
	}

	checkRefusals(t, "dynamodb_tables", []refusal{
		create("short name", "ab", nil), create("long name", strings.Repeat("a", 256), nil), create("name", "a b c", nil),
		create("key not defined", "t-1", func(in *dynamodb.CreateTableInput) { in.KeySchema = hash("other") }),
		create("index key not defined", "t-1", func(in *dynamodb.CreateTableInput) { in.GlobalSecondaryIndexes = gsi("x", nil) }),
		create("local index key not defined", "t-1", func(in *dynamodb.CreateTableInput) {
			in.LocalSecondaryIndexes = []types.LocalSecondaryIndex{{
				IndexName: aws.String("l"), KeySchema: hash("x"), Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
			}}
		}),
		create("attribute not used", "t-1", func(in *dynamodb.CreateTableInput) { in.AttributeDefinitions = attrs("id", "x") }),
		create("no throughput", "t-1", func(in *dynamodb.CreateTableInput) { in.BillingMode = "" }),
		create("no read units", "t-1", func(in *dynamodb.CreateTableInput) {
			in.BillingMode, in.ProvisionedThroughput = types.BillingModeProvisioned, units(0, 1)
		}),
		create("no write units", "t-1", func(in *dynamodb.CreateTableInput) { in.BillingMode, in.ProvisionedThroughput = "", units(1, 0) }),
		create("throughput on demand", "t-1", func(in *dynamodb.CreateTableInput) { in.ProvisionedThroughput = units(1, 1) }),
		create("index no throughput", "t-1", func(in *dynamodb.CreateTableInput) {
			in.BillingMode, in.ProvisionedThroughput = "", units(1, 1)
			in.AttributeDefinitions, in.GlobalSecondaryIndexes = attrs("id", "x"), gsi("x", nil)
		}),
		create("index throughput on demand", "t-1", func(in *dynamodb.CreateTableInput) {
			in.AttributeDefinitions, in.GlobalSecondaryIndexes = attrs("id", "x"), gsi("x", units(1, 1))
		}),
		update("no table", "none", &dynamodb.UpdateTableInput{BillingMode: types.BillingModePayPerRequest}),
		update("no table settings", "none", &dynamodb.UpdateTableInput{DeletionProtectionEnabled: aws.Bool(true)}),
		update("no table index", "none", add(units(1, 1), "x")),
		update("index key not defined", "fixed", add(units(1, 1), "id")),
		update("index no throughput", "fixed", add(nil, "x")),
		update("index throughput on demand", "demand", add(units(1, 1), "x")),
		update("index twice", "demand", add(nil, "x")),
		update("index missing", "fixed", &dynamodb.UpdateTableInput{GlobalSecondaryIndexUpdates: []types.GlobalSecondaryIndexUpdate{
			{Delete: &types.DeleteGlobalSecondaryIndexAction{IndexName: aws.String("none")}},
		}}),
		update("throughput on demand", "demand", &dynamodb.UpdateTableInput{ProvisionedThroughput: units(1, 1)}),
		update("to on demand with throughput", "fixed", &dynamodb.UpdateTableInput{
			BillingMode: types.BillingModePayPerRequest, ProvisionedThroughput: units(1, 1),
		}),
		update("to provisioned without throughput", "demand", &dynamodb.UpdateTableInput{BillingMode: types.BillingModeProvisioned}),
		update("negative units", "fixed", &dynamodb.UpdateTableInput{ProvisionedThroughput: units(-1, 1)}),
		{"stream unknown", func(ctx context.Context, cfg aws.Config) error {
			_, err := dynamodbstreams.NewFromConfig(cfg).DescribeStream(ctx, &dynamodbstreams.DescribeStreamInput{
				StreamArn: aws.String("arn:aws:dynamodb:us-east-1:123456789012:table/none/stream/2026-01-01T00:00:00.000"),
			})

			return err
		}},
	})
}
