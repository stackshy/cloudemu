package artifactregistry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

func TestFindPackageVersionAndTagGCP(t *testing.T) {
	const digest = "sha256:aa"

	m, _ := newTestMock()
	ctx := t.Context()

	_, err := m.CreateRepository(ctx, driver.RepositoryConfig{Name: "repo"})
	require.NoError(t, err)

	_, err = m.PutImage(ctx, &driver.ImageManifest{Repository: "repo", Tag: "v1", Digest: digest, SizeBytes: 1})
	require.NoError(t, err)

	img, err := m.FindVersionGCP(ctx, "repo", digest, digest)
	require.NoError(t, err)
	assert.Equal(t, digest, img.Digest)

	_, err = m.FindPackageGCP(ctx, "repo", "none")
	require.ErrorContains(t, err, "package none not found")

	_, err = m.FindVersionGCP(ctx, "repo", digest, "none")
	require.ErrorContains(t, err, "version none not found")

	require.NoError(t, m.CheckTagGCP(ctx, "repo", digest, "v1"))
	require.ErrorContains(t, m.CheckTagGCP(ctx, "repo", digest, "v2"), "tag v2 not found")

	ref := "projects/p/locations/l/repositories/repo/packages/" + digest + "/versions/"
	require.NoError(t, m.CheckTagVersionGCP(ctx, "repo", digest, ref+digest))
	require.ErrorContains(t, m.CheckTagVersionGCP(ctx, "repo", digest, ref+"other"), "not found")
	require.ErrorContains(t, m.CheckTagVersionGCP(ctx, "repo", digest, ""), "version is required")
}
