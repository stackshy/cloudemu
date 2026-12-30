package virtualmachines

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestPlatformImages(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	publishers, err := m.ListPlatformImagePublishers(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"Canonical", "MicrosoftWindowsServer", "RedHat", "Debian"}, publishers[:4])
	assert.Contains(t, publishers, "Microsoft.Azure.Extensions", "the extension publishers are listed too")
	assert.Contains(t, publishers, "Microsoft.Compute")

	offers, err := m.ListPlatformImageOffers(ctx, "canonical")
	require.NoError(t, err)
	assert.Len(t, offers, 4)

	sku, err := m.GetPlatformImageVersion(ctx, "canonical", "ubuntuserver", "18.04-lts", "18.04.202401161")
	require.NoError(t, err)
	assert.Equal(t, "Canonical/UbuntuServer/18.04-LTS", sku.Publisher+"/"+sku.Offer+"/"+sku.Name)
	assert.Equal(t, []string{"18.04.202401161"}, sku.Versions)

	sku, err = m.GetPlatformImageSKU(ctx, "canonical", "ubuntuserver", "18.04-lts")
	require.NoError(t, err)
	require.Len(t, sku.Versions, 2)

	sku.Versions[0] = "changed"

	sku, err = m.GetPlatformImageSKU(ctx, "canonical", "ubuntuserver", "18.04-lts")
	require.NoError(t, err)
	assert.NotContains(t, sku.Versions, "changed", "a caller cannot change the catalog")

	for _, c := range []struct{ publisher, offer, sku, version, want string }{
		{"ghost", "ghost", "ghost", "1", "The platform image publisher 'ghost' was not found."},
		{"Canonical", "debian-12", "ghost", "1", "The platform image offer 'debian-12' was not found."},
		{"Canonical", "UbuntuServer", "ghost", "1", "The platform image sku 'ghost' was not found."},
		{"Canonical", "UbuntuServer", "18.04-LTS", "1", "The platform image version '1' was not found."},
	} {
		_, err := m.GetPlatformImageVersion(ctx, c.publisher, c.offer, c.sku, c.version)
		assert.True(t, cerrors.IsNotFound(err))
		assert.Equal(t, c.want, cerrors.Message(err))
	}
}
