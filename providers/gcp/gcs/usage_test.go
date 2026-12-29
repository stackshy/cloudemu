package gcs

import (
	"maps"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.BucketUsage = (*Mock)(nil)

// TestDiscoveryStoredBytes: the inventory carries a bucket's bytes per storage
// class, with noncurrent generations and the soft-deleted ones until they
// expire.
func TestDiscoveryStoredBytes(t *testing.T) {
	m, clock := newMock(t)
	ctx := t.Context()

	if err := m.CreateBucket(ctx, "usage"); err != nil {
		t.Fatal(err)
	}

	if err := m.SetBucketSoftDeletePolicyGCS(ctx, "usage", int64((7 * 24 * time.Hour).Seconds())); err != nil {
		t.Fatal(err)
	}

	put := func(key string, size int, class string) {
		t.Helper()

		_, err := m.PutObjectGCS(ctx, "usage", key, make([]byte, size), "", nil,
			&driver.GCSObjectAttrs{StorageClass: class}, driver.GCSPrecondition{})
		if err != nil {
			t.Fatal(err)
		}
	}

	check := func(want map[string]int64) {
		t.Helper()

		res, err := resourcediscovery.New(resourcediscovery.ProviderGCP, "p", "us-central1",
			&resourcediscovery.Drivers{Storage: m}).ListAll(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for i := range res {
			if res[i].ID == "usage" && maps.Equal(res[i].StoredBytes, want) {
				return
			}
		}

		t.Fatalf("inventory = %+v, want StoredBytes %v", res, want)
	}

	put("live", 1, "")
	put("cold", 10, "NEARLINE")
	put("gone", 100, "COLDLINE")

	if err := m.DeleteObject(ctx, "usage", "gone"); err != nil {
		t.Fatal(err)
	}

	if err := m.SetBucketVersioning(ctx, "usage", true); err != nil {
		t.Fatal(err)
	}

	put("live", 1000, "")
	check(map[string]int64{"STANDARD": 1001, "NEARLINE": 10, "COLDLINE": 100})

	clock.Advance(8 * 24 * time.Hour)
	check(map[string]int64{"STANDARD": 1001, "NEARLINE": 10})

	if _, err := m.StoredBytes(ctx, "missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing bucket err = %v, want NotFound", err)
	}
}
