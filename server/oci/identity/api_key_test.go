package identity_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// TestAPIKeyLifecycle drives a user's API keys with the real SDK.
func TestAPIKeyLifecycle(t *testing.T) {
	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(ociprovider.New())))
	defer ts.Close()

	cfg, err := sdkconfig.OCI()
	require.NoError(t, err)

	iam, err := identity.NewIdentityClientWithConfigurationProvider(cfg)
	require.NoError(t, err)

	iam.Host = ts.URL
	ctx, once := t.Context(), common.NoRetryPolicy()
	meta := common.RequestMetadata{RetryPolicy: &once}

	user, err := iam.CreateUser(ctx, identity.CreateUserRequest{
		CreateUserDetails: identity.CreateUserDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String("signer"), Description: common.String("signs"),
		},
		RequestMetadata: meta,
	})
	require.NoError(t, err)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	upload := identity.UploadApiKeyRequest{
		UserId: user.Id, RequestMetadata: meta,
		CreateApiKeyDetails: identity.CreateApiKeyDetails{
			Key: common.String(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))),
		},
	}

	made, err := iam.UploadApiKey(ctx, upload)
	require.NoError(t, err)
	assert.Equal(t, config.DefaultTenancyOCID+"/"+*user.Id+"/"+*made.Fingerprint, *made.KeyId)
	assert.Equal(t, identity.ApiKeyLifecycleStateActive, made.LifecycleState)

	_, err = iam.UploadApiKey(ctx, upload)
	require.Error(t, err, "the same key twice")

	list := identity.ListApiKeysRequest{UserId: user.Id, RequestMetadata: meta}

	keys, err := iam.ListApiKeys(ctx, list)
	require.NoError(t, err)
	require.Len(t, keys.Items, 1)
	assert.Equal(t, *made.Fingerprint, *keys.Items[0].Fingerprint)

	remove := identity.DeleteApiKeyRequest{UserId: user.Id, Fingerprint: made.Fingerprint, RequestMetadata: meta}

	_, err = iam.DeleteApiKey(ctx, remove)
	require.NoError(t, err)

	keys, err = iam.ListApiKeys(ctx, list)
	require.NoError(t, err)
	assert.Empty(t, keys.Items)

	_, err = iam.DeleteApiKey(ctx, remove)

	failure, ok := common.IsServiceError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, http.StatusNotFound, failure.GetHTTPStatusCode())
}
