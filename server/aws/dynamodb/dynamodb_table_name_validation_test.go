// dynamodb_table_name_validation_test.go: CreateTable must reject table names
// outside DynamoDB's 3-255 character [a-zA-Z0-9_.-] constraint with a
// ValidationException, while names using every allowed punctuation class
// still create successfully.
package dynamodb_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDDBCreateTableInvalidTableName(t *testing.T) {
	client, _ := newSuiteDDBEnv(t)
	ctx := context.Background()

	for _, name := range []string{"ab", "bad name", strings.Repeat("a", 256)} {
		_, err := client.CreateTable(ctx, &dynamodb.CreateTableInput{
			TableName:   aws.String(name),
			BillingMode: ddbtypes.BillingModePayPerRequest,
			KeySchema: []ddbtypes.KeySchemaElement{
				{AttributeName: aws.String("id"), KeyType: ddbtypes.KeyTypeHash},
			},
			AttributeDefinitions: []ddbtypes.AttributeDefinition{
				{AttributeName: aws.String("id"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			},
		})

		require.Error(t, err, "table name %q", name)
		assert.Equal(t, "ValidationException", apiErrorCode(t, err), "table name %q", name)
	}
}

func TestDDBCreateTableValidPunctuatedTableName(t *testing.T) {
	client, _ := newSuiteDDBEnv(t)
	ctx := context.Background()

	out, err := client.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:   aws.String("a.b-c_d"),
		BillingMode: ddbtypes.BillingModePayPerRequest,
		KeySchema: []ddbtypes.KeySchemaElement{
			{AttributeName: aws.String("id"), KeyType: ddbtypes.KeyTypeHash},
		},
		AttributeDefinitions: []ddbtypes.AttributeDefinition{
			{AttributeName: aws.String("id"), AttributeType: ddbtypes.ScalarAttributeTypeS},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "a.b-c_d", aws.ToString(out.TableDescription.TableName))
}
