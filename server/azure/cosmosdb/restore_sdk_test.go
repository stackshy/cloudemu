package cosmosdb_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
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

// TestCosmosTTLAfterRestore lets the default TTL of a container pass after a
// restore: the document written before it is gone, the one that opts out stays.
func TestCosmosTTLAfterRestore(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	src := cloudemu.NewAzure(config.WithClock(clk)).CosmosDB
	env := newSQLEnvWith(t, src)
	pk := azcosmos.NewPartitionKeyString("a")

	env.createAccount(t, tsGroup, tsAccount, "eastus")
	env.putDatabase(t, tsGroup, tsAccount, tsDB, nil)
	env.putContainer(t, tsGroup, tsAccount, tsDB, sqlTestContainer(4), nil)

	items, err := newDataPlaneClient(t, env, tsAccount).NewContainer(tsDB, tsChild)
	require.NoError(t, err)

	for _, body := range []string{`{"id":"gone","pk":"a"}`, `{"id":"kept","pk":"a","ttl":-1}`} {
		_, err = items.CreateItem(ctx, pk, []byte(body), nil)
		require.NoError(t, err)
	}

	saved, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := cloudemu.NewAzure(config.WithClock(clk)).CosmosDB
	require.NoError(t, dst.Restore(ctx, saved))

	items, err = newDataPlaneClient(t, newSQLEnvWith(t, dst), tsAccount).NewContainer(tsDB, tsChild)
	require.NoError(t, err)

	_, err = items.ReadItem(ctx, pk, "gone", nil)
	require.NoError(t, err, "before the TTL")

	clk.Advance(6 * time.Second)

	page, err := items.NewQueryItemsPager("SELECT * FROM c", pk, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, page.Items, 1, "a query returns the expired document")

	_, err = items.ReadItem(ctx, pk, "gone", nil)
	require.True(t, isRespStatus(err, http.StatusNotFound), "after the TTL: %v", err)

	_, err = items.ReadItem(ctx, pk, "kept", nil)
	require.NoError(t, err)
}
