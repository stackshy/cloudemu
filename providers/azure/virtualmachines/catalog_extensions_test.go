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
		assert.NotEmpty(t, img.HandlerSchema)
	}

	assert.Contains(t, names, "CustomScript")

	versions, err := m.ListExtensionImageVersions(ctx, "Microsoft.Azure.Extensions", "customscript")
	require.NoError(t, err)
	require.NotEmpty(t, versions)
	assert.Equal(t, versions[len(versions)-1], "2.1.10", "versions are oldest first")

	img, err := m.GetExtensionImageVersion(ctx, "Microsoft.Azure.Extensions", "CustomScript", "2.1.10")
	require.NoError(t, err)
	assert.Equal(t, "CustomScript", img.Type)
	assert.Equal(t, "Linux", img.OSType)
	assert.True(t, img.VMScaleSetEnabled)

	// A caller cannot change catalog data through a returned slice.
	versions[0] = "changed"
	again, err := m.ListExtensionImageVersions(ctx, "Microsoft.Azure.Extensions", "CustomScript")
	require.NoError(t, err)
	assert.NotContains(t, again, "changed")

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
