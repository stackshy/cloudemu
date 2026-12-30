package dynamodb_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestUnlockEffectsSDK checks that a Lambda mapped to a table's stream gets one
// batch per write request, and may write into the same table while it runs.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{DynamoDB: cloud.DynamoDB, Lambda: cloud.Lambda}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	client, fns := dynamodb.NewFromConfig(cfg), awslambda.NewFromConfig(cfg)

	table, err := client.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String("tbl"), BillingMode: ddbtypes.BillingModePayPerRequest,
		AttributeDefinitions: []ddbtypes.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS}},
		KeySchema:            []ddbtypes.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash}},
		StreamSpecification: &ddbtypes.StreamSpecification{
			StreamEnabled: aws.Bool(true), StreamViewType: ddbtypes.StreamViewTypeNewAndOldImages,
		},
	})
	require.NoError(t, err)

	_, err = fns.CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("f"), Runtime: lambdatypes.RuntimeProvidedal2023, Handler: aws.String("main"),
		Role: aws.String("arn:aws:iam::123456789012:role/r"), Code: &lambdatypes.FunctionCode{ZipFile: []byte("x")},
	})
	require.NoError(t, err)

	var batches []int

	cloud.Lambda.RegisterHandler("f", func(ctx context.Context, payload []byte) ([]byte, error) {
		var event struct{ Records []json.RawMessage }
		if err := json.Unmarshal(payload, &event); err != nil {
			return nil, err
		}

		if batches = append(batches, len(event.Records)); len(batches) > 1 {
			return nil, nil
		}

		return nil, cloud.DynamoDB.PutItem(ctx, "tbl", map[string]any{"pk": "from-lambda"})
	})

	_, err = fns.CreateEventSourceMapping(ctx, &awslambda.CreateEventSourceMappingInput{
		FunctionName: aws.String("f"), EventSourceArn: table.TableDescription.LatestStreamArn,
		StartingPosition: lambdatypes.EventSourcePositionLatest,
	})
	require.NoError(t, err)

	put := func(pk string) ddbtypes.TransactWriteItem {
		return ddbtypes.TransactWriteItem{Put: &ddbtypes.Put{
			TableName: aws.String("tbl"), Item: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: pk}},
		}}
	}

	_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []ddbtypes.TransactWriteItem{put("a"), put("b")},
	})
	require.NoError(t, err)
	require.Equal(t, []int{2, 1}, batches)

	got, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String("tbl"), Key: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "from-lambda"}},
	})
	require.NoError(t, err)
	require.NotEmpty(t, got.Item)
}
