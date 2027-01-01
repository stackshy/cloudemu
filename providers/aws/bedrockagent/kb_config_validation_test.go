package bedrockagent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bedrockagent/driver"
)

const (
	testVectorKB = `{"type":"VECTOR","vectorKnowledgeBaseConfiguration":{"embeddingModelArn":"arn:aws:bedrock:us-east-1::foundation-model/m"}}`
	testSecret   = "arn:aws:secretsmanager:us-east-1:123456789012:secret:s-AbCdEf"
)

func TestStorageConfigurationRules(t *testing.T) {
	cases := []struct {
		name    string
		storage string
		wantErr string
	}{
		{"missing type", `{"opensearchServerlessConfiguration":{}}`, "storageConfiguration.type"},
		{"unknown type", `{"type":"WEAVIATE"}`, "Member must satisfy enum value set"},
		{"type without config", `{"type":"OPENSEARCH_SERVERLESS"}`, "opensearchServerlessConfiguration is required"},
		{"mismatched config", `{"type":"PINECONE","opensearchServerlessConfiguration":{"collectionArn":"a"}}`, "does not match"},
		{"missing required field", `{"type":"OPENSEARCH_SERVERLESS","opensearchServerlessConfiguration":` +
			`{"vectorIndexName":"i","fieldMapping":{}}}`, "opensearchServerlessConfiguration.collectionArn"},
		{"rds missing fields", `{"type":"RDS","rdsConfiguration":{"databaseName":"d"}}`, "rdsConfiguration.tableName"},
		{"s3 vectors without config", `{"type":"S3_VECTORS"}`, "s3VectorsConfiguration is required"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newMock()
			ctx := context.Background()
			cfg := driver.KnowledgeBaseConfig{
				Name: "kb", RoleArn: "role", KnowledgeBaseConfiguration: json.RawMessage(testVectorKB),
				StorageConfiguration: json.RawMessage(tc.storage),
			}

			_, err := m.CreateKnowledgeBase(ctx, cfg)
			require.Error(t, err)
			assert.True(t, cerrors.IsInvalidArgument(err))
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestStorageConfigurationAcceptsEveryType(t *testing.T) {
	fm := `"fieldMapping":{"metadataField":"m","textField":"t","vectorField":"v"}`
	valid := map[string]string{
		"aoss": `{"type":"OPENSEARCH_SERVERLESS","opensearchServerlessConfiguration":{"collectionArn":"a","vectorIndexName":"i",` + fm + `}}`,
		"pinecone": `{"type":"PINECONE","pineconeConfiguration":{"connectionString":"c","credentialsSecretArn":"` + testSecret +
			`",` + fm + `}}`,
		"redis": `{"type":"REDIS_ENTERPRISE_CLOUD","redisEnterpriseCloudConfiguration":{"credentialsSecretArn":"s","endpoint":"e",` +
			`"vectorIndexName":"i",` + fm + `}}`,
		"rds": `{"type":"RDS","rdsConfiguration":{"credentialsSecretArn":"s","databaseName":"d","resourceArn":"r","tableName":"t",` +
			fm + `}}`,
		"mongo": `{"type":"MONGO_DB_ATLAS","mongoDbAtlasConfiguration":{"collectionName":"c","credentialsSecretArn":"s",` +
			`"databaseName":"d","endpoint":"e","vectorIndexName":"i",` + fm + `}}`,
		"neptune": `{"type":"NEPTUNE_ANALYTICS","neptuneAnalyticsConfiguration":{"graphArn":"g",` + fm + `}}`,
		"osmc": `{"type":"OPENSEARCH_MANAGED_CLUSTER","opensearchManagedClusterConfiguration":{"domainArn":"d",` +
			`"domainEndpoint":"https://e","vectorIndexName":"i",` + fm + `}}`,
		"s3vectors": `{"type":"S3_VECTORS","s3VectorsConfiguration":{"indexName":"idx"}}`,
	}

	for name, storage := range valid {
		t.Run(name, func(t *testing.T) {
			_, err := newMock().CreateKnowledgeBase(context.Background(), driver.KnowledgeBaseConfig{
				Name: "kb", RoleArn: "role", KnowledgeBaseConfiguration: json.RawMessage(testVectorKB),
				StorageConfiguration: json.RawMessage(storage),
			})
			require.NoError(t, err)
		})
	}
}

func TestKnowledgeBaseConfigurationRules(t *testing.T) {
	cases := map[string]string{
		"unknown type":           `{"type":"GRAPH"}`,
		"vector without config":  `{"type":"VECTOR"}`,
		"vector no model":        `{"type":"VECTOR","vectorKnowledgeBaseConfiguration":{}}`,
		"kendra without config":  `{"type":"KENDRA"}`,
		"sql without config":     `{"type":"SQL"}`,
		"kendra with vector cfg": `{"type":"KENDRA","vectorKnowledgeBaseConfiguration":{"embeddingModelArn":"m"}}`,
	}

	for name, kbc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newMock().CreateKnowledgeBase(context.Background(), driver.KnowledgeBaseConfig{
				Name: "kb", RoleArn: "role", KnowledgeBaseConfiguration: json.RawMessage(kbc),
			})
			assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
		})
	}
}

func TestUpdateKnowledgeBaseAppliesConfigurationRules(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	kb, err := m.CreateKnowledgeBase(ctx, driver.KnowledgeBaseConfig{
		Name: "kb", RoleArn: "role", KnowledgeBaseConfiguration: json.RawMessage(testVectorKB),
		StorageConfiguration: json.RawMessage(`{"type":"S3_VECTORS","s3VectorsConfiguration":{"indexName":"idx"}}`),
	})
	require.NoError(t, err)

	_, err = m.UpdateKnowledgeBase(ctx, kb.ID, driver.KnowledgeBaseConfig{
		Name: "kb", RoleArn: "role", KnowledgeBaseConfiguration: json.RawMessage(testVectorKB),
		StorageConfiguration: json.RawMessage(`{"type":"PINECONE"}`),
	})
	assert.True(t, cerrors.IsInvalidArgument(err))
}
