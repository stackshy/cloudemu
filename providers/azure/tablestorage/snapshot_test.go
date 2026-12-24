package tablestorage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	driver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

func TestSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	src := New(config.NewOptions())

	require.NoError(t, src.CreateTable(ctx, "empty"))
	require.NoError(t, src.CreateTable(ctx, "orders"))

	etag, err := src.InsertEntity(ctx, "orders", "p", "r", driver.Entity{
		"PartitionKey": "p", "RowKey": "r", "Price": 2.5, "Paid": true,
		"Big": "9007199254740993", "Big@odata.type": "Edm.Int64",
	})
	require.NoError(t, err)

	data, err := src.Snapshot(ctx, false)
	require.NoError(t, err)

	dst := New(config.NewOptions())
	require.NoError(t, dst.Restore(ctx, data))

	tables, err := dst.ListTables(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"empty", "orders"}, tables)

	want, err := src.GetEntity(ctx, "orders", "p", "r")
	require.NoError(t, err)

	got, err := dst.GetEntity(ctx, "orders", "p", "r")
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, int64(9007199254740993), got["Big"])

	// An ETag held from before the restore still satisfies If-Match.
	next, err := dst.UpdateEntity(ctx, "orders", "p", "r", driver.Entity{"Paid": false}, driver.UpdateModeMerge, etag)
	require.NoError(t, err)
	assert.NotEqual(t, etag, next)
}
