package bedrockagent_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsba "github.com/aws/aws-sdk-go-v2/service/bedrockagent"
	batypes "github.com/aws/aws-sdk-go-v2/service/bedrockagent/types"
)

// TestKnowledgeBaseConfigurationMustMatchType covers storage and knowledge
// base types that arrive without, or with the wrong, settings block, on both
// CreateKnowledgeBase and UpdateKnowledgeBase.
func TestKnowledgeBaseConfigurationMustMatchType(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	cases := map[string]func(in *awsba.CreateKnowledgeBaseInput){
		"storage type without its configuration": func(in *awsba.CreateKnowledgeBaseInput) {
			in.StorageConfiguration = &batypes.StorageConfiguration{Type: batypes.KnowledgeBaseStorageTypeOpensearchServerless}
		},
		"storage configuration of another type": func(in *awsba.CreateKnowledgeBaseInput) {
			in.StorageConfiguration.Type = batypes.KnowledgeBaseStorageTypePinecone
		},
		"pinecone without its configuration": func(in *awsba.CreateKnowledgeBaseInput) {
			in.StorageConfiguration = &batypes.StorageConfiguration{Type: batypes.KnowledgeBaseStorageTypePinecone}
		},
		"vector base without vector configuration": func(in *awsba.CreateKnowledgeBaseInput) {
			in.KnowledgeBaseConfiguration.VectorKnowledgeBaseConfiguration = nil
		},
		"kendra base without kendra configuration": func(in *awsba.CreateKnowledgeBaseInput) {
			in.KnowledgeBaseConfiguration = &batypes.KnowledgeBaseConfiguration{Type: batypes.KnowledgeBaseTypeKendra}
			in.StorageConfiguration = nil
		},
		"sql base without sql configuration": func(in *awsba.CreateKnowledgeBaseInput) {
			in.KnowledgeBaseConfiguration = &batypes.KnowledgeBaseConfiguration{Type: batypes.KnowledgeBaseTypeSql}
			in.StorageConfiguration = nil
		},
	}

	for name, mutate := range cases {
		t.Run("create "+name, func(t *testing.T) {
			in := vectorKBInput("kb-"+strings.ReplaceAll(name, " ", "-"), nil)
			mutate(in)

			_, err := client.CreateKnowledgeBase(ctx, in)
			requireValidationException(t, err)
		})
	}

	id := createKnowledgeBase(t, client, "update-target")

	for name, mutate := range cases {
		t.Run("update "+name, func(t *testing.T) {
			src := vectorKBInput("x", nil)
			mutate(src)

			_, err := client.UpdateKnowledgeBase(ctx, &awsba.UpdateKnowledgeBaseInput{
				KnowledgeBaseId: aws.String(id), Name: aws.String("update-target"), RoleArn: aws.String(roleArn),
				KnowledgeBaseConfiguration: src.KnowledgeBaseConfiguration, StorageConfiguration: src.StorageConfiguration,
			})
			requireValidationException(t, err)
		})
	}
}

func requireValidationException(t *testing.T, err error) {
	t.Helper()

	var ve *batypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationException, got %T: %v", err, err)
	}
}
