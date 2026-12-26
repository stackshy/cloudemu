package gcs

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	if err := errors.Join(
		m.CreateBucket(ctx, "bucket"),
		m.SetBucketVersioning(ctx, "bucket", true),
		m.PutObject(ctx, "bucket", "k", []byte("before"), "text/plain", map[string]string{"m": "1"}),
		m.PutBucketTagging(ctx, "bucket", map[string]string{"env": "before"}),
	); err != nil {
		t.Fatal(err)
	}
	up, err := m.CreateMultipartUpload(ctx, "bucket", "open", "text/plain")
	if err != nil {
		t.Fatal(err)
	}

	err = snapshottest.Isolated(ctx, m, func() error {
		_, partErr := m.UploadPart(ctx, "bucket", "open", up.UploadID, 1, []byte("part"))

		return errors.Join(
			partErr,
			m.PutObject(ctx, "bucket", "k", []byte("after"), "text/plain", nil),
			m.PutObjectTagging(ctx, "bucket", "k", map[string]string{"tag": "after"}),
			m.PutBucketTagging(ctx, "bucket", map[string]string{"env": "after"}),
			m.CreateBucket(ctx, "other"),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
