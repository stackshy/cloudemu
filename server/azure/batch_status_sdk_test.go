package azure_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/batch/armbatch/v3"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func TestBatchCreateAndRegenerateKeys(t *testing.T) {
	ctx := context.Background()
	opts, _ := lroOptions(t)
	accounts, err := armbatch.NewAccountClient(lroSub, sdkconfig.AzureCredential(), opts)
	noErr(t, err)
	pools, err := armbatch.NewPoolClient(lroSub, sdkconfig.AzureCredential(), opts)
	noErr(t, err)

	params := armbatch.AccountCreateParameters{Location: to.Ptr("eastus")}

	// A create and the retry of it.
	for range 2 {
		poller, err := accounts.BeginCreate(ctx, lroRG, "batchone", params, nil)
		finish(t, poller, err)

		_, err = pools.Create(ctx, lroRG, "batchone", "p1", armbatch.Pool{
			Properties: &armbatch.PoolProperties{VMSize: to.Ptr("STANDARD_D2s_v3")},
		}, nil)
		noErr(t, err)
	}

	before, err := accounts.GetKeys(ctx, lroRG, "batchone", nil)
	noErr(t, err)

	after, err := accounts.RegenerateKey(ctx, lroRG, "batchone",
		armbatch.AccountRegenerateKeyParameters{KeyName: to.Ptr(armbatch.AccountKeyTypePrimary)}, nil)
	noErr(t, err)

	if *after.Primary == *before.Primary || *after.Secondary != *before.Secondary {
		t.Fatal("regenerateKeys must rotate only the primary key")
	}

	delPool, err := pools.BeginDelete(ctx, lroRG, "batchone", "p1", nil)
	finish(t, delPool, err)

	_, err = pools.Get(ctx, lroRG, "batchone", "p1", nil)
	wantNotFound(t, err)

	delAccount, err := accounts.BeginDelete(ctx, lroRG, "batchone", nil)
	finish(t, delAccount, err)

	_, err = accounts.Get(ctx, lroRG, "batchone", nil)
	wantNotFound(t, err)
}
