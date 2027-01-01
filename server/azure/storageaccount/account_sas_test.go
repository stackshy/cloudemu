package storageaccount_test

import (
	"context"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// newStorageFactory serves one provider over TLS and returns an armstorage
// client factory with an account "stsas1" created in rg-1.
func newStorageFactory(t *testing.T, kind armstorage.Kind, sku armstorage.SKUName) *armstorage.ClientFactory {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{BlobStorage: cloudP.BlobStorage}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}

	f, err := armstorage.NewClientFactory("sub-1", sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	poller, err := f.NewAccountsClient().BeginCreate(context.Background(), "rg-1", "stsas1", armstorage.AccountCreateParameters{
		Kind: to.Ptr(kind), Location: to.Ptr("eastus"), SKU: &armstorage.SKU{Name: to.Ptr(sku)},
		// The tier is sent for every kind, as az does with --access-tier, so the
		// tier tests also prove the request value does not override the kind.
		Properties: &armstorage.AccountPropertiesCreateParameters{AccessTier: to.Ptr(armstorage.AccessTierHot)},
	}, nil)
	require.NoError(t, err)

	_, err = poller.PollUntilDone(context.Background(), &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	require.NoError(t, err)

	return f
}

func TestSDKListAccountAndServiceSas(t *testing.T) {
	ctx := context.Background()
	accounts := newStorageFactory(t, armstorage.KindStorageV2, armstorage.SKUNameStandardLRS).NewAccountsClient()
	expiry := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

	acct, err := accounts.ListAccountSAS(ctx, "rg-1", "stsas1", armstorage.AccountSasParameters{
		Services:               to.Ptr(armstorage.ServicesB),
		ResourceTypes:          to.Ptr(armstorage.SignedResourceTypesO),
		Permissions:            to.Ptr(armstorage.PermissionsR),
		SharedAccessExpiryTime: &expiry,
	}, nil)
	require.NoError(t, err)

	q, err := url.ParseQuery(*acct.AccountSasToken)
	require.NoError(t, err)
	assert.Equal(t, "b", q.Get("ss"))
	assert.Equal(t, "o", q.Get("srt"))
	assert.Equal(t, "r", q.Get("sp"))
	assert.Equal(t, "2030-01-01T00:00:00Z", q.Get("se"))
	assert.NotEmpty(t, q.Get("sig"))

	svc, err := accounts.ListServiceSAS(ctx, "rg-1", "stsas1", armstorage.ServiceSasParameters{
		CanonicalizedResource:  to.Ptr("/blob/stsas1/data"),
		Resource:               to.Ptr(armstorage.SignedResourceC),
		Permissions:            to.Ptr(armstorage.PermissionsL),
		SharedAccessExpiryTime: &expiry,
	}, nil)
	require.NoError(t, err)

	q, err = url.ParseQuery(*svc.ServiceSasToken)
	require.NoError(t, err)
	assert.Equal(t, "c", q.Get("sr"))
	assert.NotEmpty(t, q.Get("sig"))

	_, err = accounts.RevokeUserDelegationKeys(ctx, "rg-1", "stsas1", nil)
	require.NoError(t, err)

	_, err = accounts.ListAccountSAS(ctx, "rg-1", "nosuchacct", armstorage.AccountSasParameters{
		Services: to.Ptr(armstorage.ServicesB), ResourceTypes: to.Ptr(armstorage.SignedResourceTypesO),
		Permissions: to.Ptr(armstorage.PermissionsR), SharedAccessExpiryTime: &expiry,
	}, nil)
	require.Error(t, err, "SAS for a missing account")
}

func TestSDKEncryptionScopes(t *testing.T) {
	ctx := context.Background()
	scopes := newStorageFactory(t, armstorage.KindStorageV2, armstorage.SKUNameStandardLRS).NewEncryptionScopesClient()

	put, err := scopes.Put(ctx, "rg-1", "stsas1", "scope1", armstorage.EncryptionScope{}, nil)
	require.NoError(t, err)
	assert.Equal(t, armstorage.EncryptionScopeSourceMicrosoftStorage, *put.EncryptionScopeProperties.Source)
	assert.Equal(t, armstorage.EncryptionScopeStateEnabled, *put.EncryptionScopeProperties.State)
	require.NotNil(t, put.EncryptionScopeProperties.CreationTime)

	patched, err := scopes.Patch(ctx, "rg-1", "stsas1", "scope1", armstorage.EncryptionScope{
		EncryptionScopeProperties: &armstorage.EncryptionScopeProperties{State: to.Ptr(armstorage.EncryptionScopeStateDisabled)},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, armstorage.EncryptionScopeStateDisabled, *patched.EncryptionScopeProperties.State)
	assert.Equal(t, armstorage.EncryptionScopeSourceMicrosoftStorage, *patched.EncryptionScopeProperties.Source)

	got, err := scopes.Get(ctx, "rg-1", "stsas1", "scope1", nil)
	require.NoError(t, err)
	assert.Equal(t, "scope1", *got.Name)
	assert.Equal(t, "Microsoft.Storage/storageAccounts/encryptionScopes", *got.Type)

	page, err := scopes.NewListPager("rg-1", "stsas1", nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, page.Value, 1)

	_, err = scopes.Get(ctx, "rg-1", "stsas1", "missing", nil)
	require.Error(t, err)

	_, err = scopes.Patch(ctx, "rg-1", "stsas1", "missing", armstorage.EncryptionScope{}, nil)
	require.Error(t, err, "PATCH needs an existing scope")

	_, err = scopes.Put(ctx, "rg-1", "stsas1", "kvscope", armstorage.EncryptionScope{
		EncryptionScopeProperties: &armstorage.EncryptionScopeProperties{Source: to.Ptr(armstorage.EncryptionScopeSourceMicrosoftKeyVault)},
	}, nil)
	require.Error(t, err, "a Key Vault scope needs a key URI")
}

func TestSDKPremiumFileAccountHasNoAccessTier(t *testing.T) {
	accounts := newStorageFactory(t, armstorage.KindFileStorage, armstorage.SKUNamePremiumLRS).NewAccountsClient()

	got, err := accounts.GetProperties(context.Background(), "rg-1", "stsas1", nil)
	require.NoError(t, err)
	assert.Nil(t, got.Properties.AccessTier, "FileStorage accounts report no access tier")
}

func TestSDKPremiumBlockBlobAccountHasNoAccessTier(t *testing.T) {
	accounts := newStorageFactory(t, armstorage.KindBlockBlobStorage, armstorage.SKUNamePremiumLRS).NewAccountsClient()

	got, err := accounts.GetProperties(context.Background(), "rg-1", "stsas1", nil)
	require.NoError(t, err)
	assert.Nil(t, got.Properties.AccessTier, "BlockBlobStorage accounts report no access tier")
}
