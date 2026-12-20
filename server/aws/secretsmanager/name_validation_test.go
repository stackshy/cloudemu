package secretsmanager_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssm "github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateSecretValidatesName(t *testing.T) {
	tests := []struct {
		name    string
		secret  string
		invalid bool
	}{
		{"space", "bad name", true},
		{"colon", "bad:name", true},
		{"asterisk", "bad*name", true},
		{"service-managed name", "events!connection/example/id", true},
		{"over 512 characters", strings.Repeat("a", 513), true},
		{"exactly 512 characters", strings.Repeat("a", 512), false},
		{"every allowed punctuation character", "app/prod_db+key=1.v2@team-a", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := newSecretsClient(t)
			_, err := client.CreateSecret(context.Background(), &awssm.CreateSecretInput{
				Name:         aws.String(tc.secret),
				SecretString: aws.String("v"),
			})
			if !tc.invalid {
				require.NoError(t, err)
				return
			}

			var apiErr smithy.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, "ValidationException", apiErr.ErrorCode())

			var responseErr *smithyhttp.ResponseError
			require.ErrorAs(t, err, &responseErr)
			assert.Equal(t, http.StatusBadRequest, responseErr.HTTPStatusCode())
		})
	}
}
