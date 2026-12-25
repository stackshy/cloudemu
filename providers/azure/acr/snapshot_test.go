package acr

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSnapshotRoundTripACR(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	_, _, err := src.CreateOrUpdateRegistry(ctx, "rg-1", "MyReg", driver.AzureRegistryConfig{
		Location: "eastus", AdminUserEnabled: true,
	})
	require.NoError(t, err)

	_, err = src.CreateRepository(ctx, driver.RepositoryConfig{Name: "app"})
	require.NoError(t, err)

	detail, err := src.PutImage(ctx, &driver.ImageManifest{Repository: "app", Tag: "v1", SizeBytes: 1024})
	require.NoError(t, err)

	require.NoError(t, src.PutLifecyclePolicy(ctx, "app", driver.LifecyclePolicy{}))

	no := false
	_, err = src.UpdateRepositoryAttributes(ctx, "app", driver.AzureChangeableAttributes{DeleteEnabled: &no})
	require.NoError(t, err)
	_, err = src.UpdateTagAttributes(ctx, "app", "v1", driver.AzureChangeableAttributes{WriteEnabled: &no})
	require.NoError(t, err)
	_, err = src.UpdateManifestAttributes(ctx, "app", detail.Digest, driver.AzureChangeableAttributes{DeleteEnabled: &no})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	reg, err := dst.GetRegistry(ctx, "rg-1", "MyReg")
	require.NoError(t, err)
	assert.Equal(t, "MyReg", reg.Name)

	repo, err := dst.GetRepository(ctx, "app")
	require.NoError(t, err)
	assert.Contains(t, repo.Name, "app")

	images, err := dst.ListImages(ctx, "app")
	require.NoError(t, err)
	require.Len(t, images, 1)
	assert.Equal(t, "app", images[0].Repository)
	assert.Contains(t, images[0].Tags, "v1")

	_, err = dst.GetLifecyclePolicy(ctx, "app")
	require.NoError(t, err)

	repoAttrs, err := dst.GetRepositoryAttributes(ctx, "app")
	require.NoError(t, err)
	assert.False(t, *repoAttrs.DeleteEnabled, "repository deleteEnabled=false must survive the round trip")

	tagAttrs, err := dst.GetTagAttributes(ctx, "app", "v1")
	require.NoError(t, err)
	assert.False(t, *tagAttrs.WriteEnabled, "tag writeEnabled=false must survive the round trip")

	manifestAttrs, err := dst.GetManifestAttributes(ctx, "app", detail.Digest)
	require.NoError(t, err)
	assert.False(t, *manifestAttrs.DeleteEnabled, "manifest deleteEnabled=false must survive the round trip")
}
