package blobstorage

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestListing pages 10,000 blobs by prefix and delimiter.
func TestListing(t *testing.T) {
	m := newTestMock()
	drivertest.RunListing(t, m)

	ctr, _ := m.containers.Get("listing")
	drivertest.RunListingCost(t, ctr.objects, func(blobs pagination.Ranger[*blobObject], opts driver.ListOptions) *driver.ListResult {
		res, err := listPage(blobs, &opts)
		require.NoError(t, err)

		return res
	})
}
