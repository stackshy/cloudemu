package blobstorage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestOneSnapshotAndVersion copies and deletes one record of a blob: the live
// blob and its other records stay.
func TestOneSnapshotAndVersion(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.SetBlobServiceProperties(ctx, AccountName, driver.BlobServiceProperties{IsVersioningEnabled: true}))
	require.NoError(t, m.CreateBucket(ctx, "c"))

	put := func(body string) *driver.ObjectInfo {
		require.NoError(t, m.PutObject(ctx, "c", "b", []byte(body), "", nil))
		info, err := m.HeadObject(ctx, "c", "b")
		require.NoError(t, err)

		return info
	}

	first := put("old")
	snap, _, err := m.CreateBlobSnapshot(ctx, "c", "b")
	require.NoError(t, err)
	other, _, err := m.CreateBlobSnapshot(ctx, "c", "b")
	require.NoError(t, err)
	put("live")

	read := func(key string) string {
		obj, err := m.GetObject(ctx, "c", key)
		require.NoError(t, err)

		return string(obj.Data)
	}

	src := driver.CopySource{Bucket: "c", Key: "b"}
	copies := map[string]*driver.CopyObjectRequest{
		"snapshot": {DstBucket: "c", DstKey: "snapshot", Src: src, SrcSnapshot: snap},
		"version":  {DstBucket: "c", DstKey: "version", Src: src, SrcVersionID: first.VersionID},
	}

	for name, req := range copies {
		_, err := m.CopyObjectV2(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, "old", read(name))
	}

	_, err = m.CopyObjectV2(ctx, &driver.CopyObjectRequest{DstBucket: "c", DstKey: "x", Src: src, SrcSnapshot: "none"})
	assert.True(t, cerrors.IsNotFound(err), "copy of a missing snapshot: %v", err)
	_, err = m.CopyObjectV2(ctx, &driver.CopyObjectRequest{DstBucket: "c", DstKey: "x", Src: src, SrcSnapshot: snap, SrcVersionID: first.VersionID})
	assert.True(t, cerrors.IsInvalidArgument(err), "copy of a snapshot and a version: %v", err)

	assert.Equal(t, driver.BlobReasonInvalidOperation, cerrors.ReasonOf(m.DeleteBlobSnapshot(ctx, "c", "b", snap, "include")))
	require.NoError(t, m.DeleteBlobSnapshot(ctx, "c", "b", snap, ""))
	assert.True(t, cerrors.IsNotFound(m.DeleteBlobSnapshot(ctx, "c", "b", snap, "")))
	assert.True(t, cerrors.IsNotFound(m.DeleteBlobSnapshot(ctx, "none", "b", snap, "")))

	_, err = m.GetBlobSnapshot(ctx, "c", "b", other)
	require.NoError(t, err)
	assert.Equal(t, "live", read("b"))
}
