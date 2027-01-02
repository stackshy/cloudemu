package storageaccount_test

import (
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestStorageProviderOperations lists the catalog through the Azure SDK with no accounts provisioned.
func TestStorageProviderOperations(t *testing.T) {
	env := newNSEnv(t)
	client, err := armstorage.NewOperationsClient(sdkconfig.AzureCredential(), env.clientOpts())
	require.NoError(t, err)

	pager := client.NewListPager(nil)
	names := make([]string, 0)

	for pager.More() {
		page, pageErr := pager.NextPage(t.Context())
		require.NoError(t, pageErr)

		for _, op := range page.Value {
			require.NotNil(t, op)
			require.NotNil(t, op.Name)
			require.NotNil(t, op.Display)
			assert.NotEmpty(t, op.Display.Operation)
			assert.NotEmpty(t, op.Display.Description)

			names = append(names, *op.Name)
		}
	}

	assert.Contains(t, names, "Microsoft.Storage/storageAccounts/read")
	assert.Contains(t, names, "Microsoft.Storage/storageAccounts/listKeys/action")
}

func TestStorageOperationsRouting(t *testing.T) {
	env := newNSEnv(t)
	const path = "/providers/microsoft.storage/OPERATIONS/?api-version=2023-05-01"

	status, body := env.raw(http.MethodGet, path, "")
	require.Equal(t, http.StatusOK, status, body)

	status, _ = env.raw(http.MethodPost, path, "")
	assert.Equal(t, http.StatusMethodNotAllowed, status)
}
