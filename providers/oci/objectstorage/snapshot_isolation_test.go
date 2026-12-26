package objectstorage_test

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/oci/objectstorage"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	newBucket(t, m, "b")

	if err := m.PutObject(ctx, "b", "k", []byte("before"), "text/plain", map[string]string{"m": "1"}); err != nil {
		t.Fatal(err)
	}

	up, err := m.CreateMultipartUpload(ctx, "b", "open", "text/plain")
	if err != nil {
		t.Fatal(err)
	}

	err = snapshottest.Isolated(ctx, m, func() error {
		_, partErr := m.UploadPart(ctx, "b", "open", up.UploadID, 1, []byte("part"))
		_, updateErr := m.UpdateBucket(ctx, "b", objectstorage.BucketUpdate{Metadata: map[string]string{"env": "after"}})

		return errors.Join(
			partErr, updateErr,
			m.PutObject(ctx, "b", "k", []byte("after"), "text/plain", nil),
			m.CreateBucket(ctx, "other"),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
