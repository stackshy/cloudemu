package blobstorage

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// A new blob deletes the replaced bytes once it can be read. A block staged
// meanwhile belongs to the next commit, so the blocks must be dropped before.
func TestOverwriteKeepsBlocksStagedAfterTheBlobShows(t *testing.T) {
	for _, name := range blockBlobOverwrites() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithStorageEngine(rec.Storage())))
			require.NoError(t, m.CreateBucket(ctx, "c1"))
			require.NoError(t, m.PutObject(ctx, "c1", "k1", []byte("old"), "text/plain", nil))

			rec.During(t, "storage.Delete",
				func() error { return blobOverwrites()[name](ctx, m) },
				func() error { return m.StageBlock(ctx, "c1", "k1", "YQ==", []byte("next")) })

			ctr, ok := m.containers.Get("c1")
			require.True(t, ok)

			_, staged := ctr.staging.Get("k1")
			assert.True(t, staged, "the block staged after the blob showed is gone")
		})
	}
}
