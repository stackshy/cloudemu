package storageaccount_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An invalid sku name and a missing sku are both rejected with 400 instead of
// being accepted or silently defaulted to Standard_LRS.
func TestSDKStorageAccountSKUValidation(t *testing.T) {
	ctx := context.Background()
	client := newAccountsClient(t)

	cases := map[string]struct {
		sku  *armstorage.SKU
		code string
	}{
		"invalid": {&armstorage.SKU{Name: to.Ptr(armstorage.SKUName("Foo"))}, "InvalidSkuName"},
		"missing": {nil, "MissingRequiredParameter"},
	}

	for name, tc := range cases {
		_, err := client.BeginCreate(ctx, "rg-1", "skuacct"+name, armstorage.AccountCreateParameters{
			Location: to.Ptr("westus2"),
			Kind:     to.Ptr(armstorage.KindStorageV2),
			SKU:      tc.sku,
		}, nil)

		var respErr *azcore.ResponseError

		require.True(t, errors.As(err, &respErr), "%s: want a response error, got %v", name, err)
		assert.Equal(t, 400, respErr.StatusCode, name)
		assert.Equal(t, tc.code, respErr.ErrorCode, name)
	}

	_, err := client.GetProperties(ctx, "rg-1", "skuacctinvalid", nil)
	require.Error(t, err, "rejected account must not exist")
}
