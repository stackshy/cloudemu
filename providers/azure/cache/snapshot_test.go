package cache

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSnapshotRoundTripCache(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	created, err := src.CreateCache(ctx, driver.CacheConfig{Name: "c1", Engine: "redis"})
	require.NoError(t, err)
	require.NoError(t, src.Set(ctx, "c1", "k1", []byte("value1"), 0))
	require.NoError(t, src.Set(ctx, "c1", "k2", []byte("value2"), 0))

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	info, err := dst.GetCache(ctx, "c1")
	require.NoError(t, err)
	assert.Equal(t, "c1", info.Name)
	assert.Equal(t, created.ARN, info.ARN)

	item, err := dst.Get(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), item.Value)

	item2, err := dst.Get(ctx, "c1", "k2")
	require.NoError(t, err)
	assert.Equal(t, []byte("value2"), item2.Value)
}

// TestSnapshotKeepsZonesAndIdentity covers the two blocks a cache carries next
// to its properties, and that an update leaves out what it does not send.
func TestSnapshotKeepsZonesAndIdentity(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	created, err := src.CreateCache(ctx, driver.CacheConfig{
		Name: "c1", Zones: []string{"1", "2"}, Identity: &azureidentity.Identity{Type: "SystemAssigned"},
	})
	require.NoError(t, err)
	require.NotNil(t, created.Identity)
	assert.NotEmpty(t, created.Identity.PrincipalID)

	updated, err := src.UpdateCache(ctx, driver.CacheConfig{Name: "c1", Tags: map[string]string{"k": "v"}})
	require.NoError(t, err)
	assert.Equal(t, created.Zones, updated.Zones)
	assert.Equal(t, created.Identity, updated.Identity)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	info, err := dst.GetCache(ctx, "c1")
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2"}, info.Zones)
	assert.Equal(t, created.Identity, info.Identity)

	info, err = dst.UpdateCache(ctx, driver.CacheConfig{Name: "c1", Identity: &azureidentity.Identity{Type: "None"}})
	require.NoError(t, err)
	assert.Nil(t, info.Identity)
}
