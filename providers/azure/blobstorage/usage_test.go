package blobstorage

import (
	"maps"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.BucketUsage = (*Mock)(nil)

// TestDiscoveryStoredBytes: the inventory carries the bytes of an account, and
// of a container of the default account, per access tier. A blob without a tier
// takes the account's.
func TestDiscoveryStoredBytes(t *testing.T) {
	m, clock := newMock()
	ctx := t.Context()

	must := func(err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	for _, account := range []string{"versioned", "softdel"} {
		_, err := m.CreateStorageAccount(ctx, driver.StorageAccountRef{Name: account, Subscription: "s", ResourceGroup: "rg"})
		must(err)
		must(m.CreateBucket(ctx, driver.AzureContainerKey(account, "blobs")))
	}

	must(m.CreateBucket(ctx, "bare"))
	m.SetBucketAttributes("softdel", driver.AccountAttributes{SKU: "Standard_GRS", AccessTier: accessTierCool})
	must(m.SetBlobServiceProperties(ctx, "versioned", driver.BlobServiceProperties{IsVersioningEnabled: true}))
	must(m.SetBlobServiceProperties(ctx, "softdel", driver.BlobServiceProperties{DeleteRetentionEnabled: true, DeleteRetentionDays: 7}))

	put := func(container, blob string, size int) {
		t.Helper()
		must(m.PutObject(ctx, container, blob, make([]byte, size), "", nil))
	}

	put("bare", "a", 1)
	put("versioned/blobs", "a", 10)
	put("versioned/blobs", "a", 100)
	put("softdel/blobs", "live", 1000)
	put("softdel/blobs", "archived", 5)
	put("softdel/blobs", "gone", 10000)

	_, err := m.SetBlobTier(ctx, "softdel/blobs", "archived", accessTierArchive)
	must(err)
	must(m.DeleteObject(ctx, "softdel/blobs", "gone"))

	check := func(want map[string]map[string]int64) {
		t.Helper()

		res, err := resourcediscovery.New(resourcediscovery.ProviderAzure, "s", "eastus",
			&resourcediscovery.Drivers{Storage: m}).ListAll(ctx)
		must(err)

		got := map[string]map[string]int64{}
		for i := range res {
			got[res[i].ID] = res[i].StoredBytes
		}

		if !maps.EqualFunc(got, want, maps.Equal[map[string]int64, map[string]int64]) {
			t.Fatalf("StoredBytes = %v, want %v", got, want)
		}
	}

	check(map[string]map[string]int64{
		"bare": {"Hot": 1}, "versioned": {"Hot": 110}, "softdel": {"Cool": 11000, "Archive": 5},
	})

	clock.Advance(8 * 24 * time.Hour)
	check(map[string]map[string]int64{
		"bare": {"Hot": 1}, "versioned": {"Hot": 110}, "softdel": {"Cool": 1000, "Archive": 5},
	})

	if _, err := m.StoredBytes(ctx, "missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing container err = %v, want NotFound", err)
	}
}
