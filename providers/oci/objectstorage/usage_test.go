package objectstorage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/oci/objectstorage"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.BucketUsage = (*objectstorage.Mock)(nil)

// TestDiscoveryStoredBytes: the inventory carries a bucket's bytes per storage
// tier, with every version a versioned bucket keeps.
func TestDiscoveryStoredBytes(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	require.NoError(t, m.CreateBucket(ctx, "usage"))

	put := func(name string, size int, tier string) {
		t.Helper()

		_, err := m.PutObjectWith(ctx, "usage", name, make([]byte, size), objectstorage.PutOptions{StorageTier: tier})
		require.NoError(t, err)
	}

	put("plain", 1, "")
	put("cold", 10, objectstorage.TierInfrequentAccess)
	require.NoError(t, m.SetBucketVersioning(ctx, "usage", true))
	put("plain", 100, "")
	put("gone", 1000, objectstorage.TierArchive)
	require.NoError(t, m.DeleteObject(ctx, "usage", "gone"))

	res, err := resourcediscovery.New(resourcediscovery.ProviderOCI, "ocid1.compartment.oc1..x", "us-ashburn-1",
		&resourcediscovery.Drivers{Storage: m}).ListAll(ctx)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, map[string]int64{"Standard": 101, "InfrequentAccess": 10, "Archive": 1000}, res[0].StoredBytes)

	_, err = m.StoredBytes(ctx, "missing")
	assert.True(t, cerrors.IsNotFound(err), "err = %v", err)
}
