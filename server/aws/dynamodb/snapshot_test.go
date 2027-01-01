package dynamodb_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestTransactTokenAfterRestore commits a transaction, restores the provider
// into a fresh one and retries with the same token there: one write.
func TestTransactTokenAfterRestore(t *testing.T) {
	ctx := context.Background()
	client, src := newSuiteDDBEnv(t)
	restored, dst := newSuiteDDBEnv(t)
	key := map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "counter"}}

	add := func(c *dynamodb.Client) error {
		_, err := c.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
			ClientRequestToken: aws.String("restore-token"),
			TransactItems: []ddbtypes.TransactWriteItem{{Update: &ddbtypes.Update{
				TableName: aws.String("counters"), Key: key, UpdateExpression: aws.String("ADD hits :one"),
				ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":one": &ddbtypes.AttributeValueMemberN{Value: "1"}},
			}}},
		})

		return err
	}

	suiteDDBCreateTable(t, client, "counters", "pk", "")
	require.NoError(t, add(client))

	require.NoError(t, snapshottest.Copy(ctx, src, dst))

	require.NoError(t, add(restored))
	assert.Equal(t, &ddbtypes.AttributeValueMemberN{Value: "1"}, suiteDDBGet(t, restored, "counters", key).Item["hits"])
}
