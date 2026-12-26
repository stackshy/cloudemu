package s3

import (
	"maps"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.BucketUsage = (*Mock)(nil)

// TestDiscoveryStoredBytes: the inventory carries a bucket's bytes per storage
// class, with every version a versioned bucket keeps.
func TestDiscoveryStoredBytes(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	for _, b := range []string{"b", "empty"} {
		if err := m.CreateBucket(ctx, b); err != nil {
			t.Fatal(err)
		}
	}

	put := func(key string, size int, class string) {
		t.Helper()

		err := m.PutObjectWithSystemProps(ctx, "b", key, make([]byte, size), "", nil, &driver.ObjectSystemProps{StorageClass: class})
		if err != nil {
			t.Fatal(err)
		}
	}

	put("cold", 100, "GLACIER")

	if err := m.SetBucketVersioning(ctx, "b", true); err != nil {
		t.Fatal(err)
	}

	put("plain", 10, "")
	put("plain", 1000, "")
	put("gone", 10000, "STANDARD_IA")

	if err := m.DeleteObject(ctx, "b", "gone"); err != nil {
		t.Fatal(err)
	}

	res, err := resourcediscovery.New(resourcediscovery.ProviderAWS, "123456789012", "us-east-1",
		&resourcediscovery.Drivers{Storage: m}).ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]map[string]int64{}
	for i := range res {
		got[res[i].ID] = res[i].StoredBytes
	}

	want := map[string]int64{"STANDARD": 1010, "GLACIER": 100, "STANDARD_IA": 10000}
	if !maps.Equal(got["b"], want) || len(got["empty"]) != 0 {
		t.Fatalf("StoredBytes = %v, want b: %v and nothing in empty", got, want)
	}

	if _, err := m.StoredBytes(ctx, "missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing bucket err = %v, want NotFound", err)
	}
}
