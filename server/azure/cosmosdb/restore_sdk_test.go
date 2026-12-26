package cosmosdb_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestCosmosStaleEtagAfterRestore replaces a document with an _etag it had
// before a restore. The writes after the restore must not hand that _etag out
// again, so the replace answers 412.
func TestCosmosStaleEtagAfterRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAzure().CosmosDB
	env := newSQLEnvWith(t, src)
	pk := azcosmos.NewPartitionKeyString("a")
	body := []byte(`{"id":"d1","pk":"a"}`)

	env.createAccount(t, tsGroup, tsAccount, "eastus")
	env.putDatabase(t, tsGroup, tsAccount, tsDB, nil)
	env.putContainer(t, tsGroup, tsAccount, tsDB, sqlTestContainer(-1), nil)

	items, err := newDataPlaneClient(t, env, tsAccount).NewContainer(tsDB, tsChild)
	require.NoError(t, err)

	created, err := items.CreateItem(ctx, pk, body, nil)
	require.NoError(t, err)

	saved, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	replaced, err := items.ReplaceItem(ctx, pk, "d1", body, &azcosmos.ItemOptions{IfMatchEtag: &created.ETag})
	require.NoError(t, err)

	dst := cloudemu.NewAzure().CosmosDB
	require.NoError(t, dst.Restore(ctx, saved))

	items, err = newDataPlaneClient(t, newSQLEnvWith(t, dst), tsAccount).NewContainer(tsDB, tsChild)
	require.NoError(t, err)

	// The restored document still has its _etag, and the next write a new one.
	current, err := items.ReplaceItem(ctx, pk, "d1", body, &azcosmos.ItemOptions{IfMatchEtag: &created.ETag})
	require.NoError(t, err)

	for _, stale := range []azcore.ETag{created.ETag, replaced.ETag} {
		require.NotEqual(t, stale, current.ETag)

		_, err = items.ReplaceItem(ctx, pk, "d1", body, &azcosmos.ItemOptions{IfMatchEtag: &stale})
		require.True(t, isRespStatus(err, http.StatusPreconditionFailed), "stale If-Match: %v", err)
	}
}
