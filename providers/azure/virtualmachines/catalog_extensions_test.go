package virtualmachines

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestExtensionImages(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	types, err := m.ListExtensionImageTypes(ctx, "microsoft.azure.extensions")
	require.NoError(t, err)
	require.NotEmpty(t, types)

	names := make([]string, 0, len(types))
	for _, img := range types {
		names = append(names, img.Type)
		assert.Equal(t, "Linux", img.OSType)
		assert.Equal(t, "IaaS", img.ComputeRole)
		assert.Empty(t, img.HandlerSchema, "the gallery schema URL is not modeled")
	}

	assert.Contains(t, names, "CustomScript")

	versions, err := m.ListExtensionImageVersions(ctx, "Microsoft.Azure.Extensions", "customscript")
	require.NoError(t, err)
	require.NotEmpty(t, versions)
	last := versions[len(versions)-1]
	assert.Equal(t, "2.1.10", last.Version, "versions are oldest first")
	assert.Equal(t, "CustomScript", last.Image.Type, "the image keeps the catalog spelling")
	assert.Equal(t, "Microsoft.Azure.Extensions", last.Image.Publisher)
	assert.Equal(t, "Linux", last.Image.OSType)

	img, err := m.GetExtensionImageVersion(ctx, "Microsoft.Azure.Extensions", "CustomScript", "2.1.10")
	require.NoError(t, err)
	assert.Equal(t, "CustomScript", img.Type)
	assert.Equal(t, "Linux", img.OSType)
	assert.True(t, img.VMScaleSetEnabled)

	// A caller cannot change catalog data through a returned slice.
	versions[0].Version = "changed"
	again, err := m.ListExtensionImageVersions(ctx, "Microsoft.Azure.Extensions", "CustomScript")
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", again[0].Version)

	for _, c := range []struct {
		publisher, typ, version, want string
	}{
		{"Canonical", "", "", "The VM extension image publisher 'Canonical' was not found."},
		{"Microsoft.Azure.Extensions", "noSuchType", "", "The VM extension image type 'noSuchType' was not found."},
		{"Microsoft.Azure.Extensions", "CustomScript", "0.0.1", "The VM extension image version '0.0.1' was not found."},
	} {
		if c.typ == "" {
			_, err = m.ListExtensionImageTypes(ctx, c.publisher)
		} else if c.version == "" {
			_, err = m.ListExtensionImageVersions(ctx, c.publisher, c.typ)
		} else {
			_, err = m.GetExtensionImageVersion(ctx, c.publisher, c.typ, c.version)
		}

		assert.True(t, cerrors.IsNotFound(err))
		assert.Equal(t, c.want, cerrors.Message(err))
	}
}
