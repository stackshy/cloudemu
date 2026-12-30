package blobstorage

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestEngineCallDoesNotHoldServiceLock stops each operation in the middle of
// its engine call and reads the service meanwhile: a real engine can take
// seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldServiceLock(t *testing.T) {
	ctx := context.Background()
	rec := &enginetest.Recorder{}
	m := New(config.NewOptions(config.WithStorageEngine(rec.Storage())))

	for _, account := range []string{"one", "two"} {
		if _, err := m.CreateStorageAccount(ctx, driver.StorageAccountRef{Name: account, ResourceGroup: "rg"}); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.CreateBucket(ctx, "one/files"); err != nil {
		t.Fatal(err)
	}

	if err := m.PutObject(ctx, "one/files", "a.txt", []byte("hello"), "text/plain", nil); err != nil {
		t.Fatal(err)
	}

	// Creating an account takes the lock every account change needs.
	rec.During(t, "storage.Delete", func() error { return m.DeleteStorageAccount(ctx, "one") }, func() error {
		_, err := m.CreateStorageAccount(ctx, driver.StorageAccountRef{Name: "three", ResourceGroup: "rg"})

		return err
	})
}
