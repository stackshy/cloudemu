package ecr

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

func TestLayerRules(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	_, err := m.CreateRepository(ctx, driver.RepositoryConfig{Name: "app"})
	require.NoError(t, err)

	const digest = "sha256:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

	id, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)

	for _, digests := range [][]string{nil, make([]string, 101)} {
		_, err = m.FinishLayerUpload(ctx, "app", id, digests)
		require.True(t, errors.IsInvalidArgument(err), "FinishLayerUpload: %v", err)

		_, err = m.CheckLayers(ctx, "app", digests)
		require.True(t, errors.IsInvalidArgument(err), "CheckLayers: %v", err)
	}

	_, err = m.FinishLayerUpload(ctx, "app", id, []string{digest})
	requireException(t, err, "EmptyUploadException")

	_, err = m.UploadLayerPart(ctx, "app", id, 0, []byte("hello"))
	require.NoError(t, err)

	got, err := m.FinishLayerUpload(ctx, "app", id, []string{digest})
	require.NoError(t, err)
	require.Equal(t, digest, got)

	id, err = m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)
	_, err = m.UploadLayerPart(ctx, "app", id, 0, []byte("hello"))
	require.NoError(t, err)
	_, err = m.FinishLayerUpload(ctx, "app", id, []string{digest})
	requireException(t, err, "LayerAlreadyExistsException")

	absent := "sha256:" + strings.Repeat("0", 64)
	layers, err := m.CheckLayers(ctx, "app", []string{digest, "", "x y", absent})
	require.NoError(t, err)
	require.Equal(t, []driver.LayerAvailability{
		{Digest: digest, Available: true, Size: 5},
		{FailureCode: "MissingLayerDigest", FailureReason: "The layer digest is missing."},
		{Digest: "x y", FailureCode: "InvalidLayerDigest", FailureReason: "The layer digest is not valid."},
		{Digest: absent},
	}, layers)

	_, err = m.CheckLayers(ctx, "none", []string{digest})
	require.True(t, errors.IsNotFound(err), "CheckLayers: %v", err)
}

func TestSelectImages(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	_, err := m.CreateRepository(ctx, driver.RepositoryConfig{Name: "app"})
	require.NoError(t, err)

	for _, tag := range []string{"v1", "v2"} {
		_, err = m.PutImage(ctx, &driver.ImageManifest{Repository: "app", Tag: tag, Digest: "sha256:" + tag})
		require.NoError(t, err)
	}

	_, err = m.SelectImages(ctx, "app", []driver.ImageID{{Tag: "v1"}, {Tag: "v9"}}, "")
	requireException(t, err, excImageNotFound)

	for _, tc := range []struct {
		ids    []driver.ImageID
		status string
		want   int
	}{
		{[]driver.ImageID{{Tag: "v1"}}, "UNTAGGED", 1}, {nil, "", 2}, {nil, "tagged", 2}, {nil, "UNTAGGED", 0},
	} {
		got, err := m.SelectImages(ctx, "app", tc.ids, tc.status)
		require.NoError(t, err)
		require.Len(t, got, tc.want, "%+v", tc)
	}
}
