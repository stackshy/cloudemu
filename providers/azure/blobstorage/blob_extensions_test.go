package blobstorage

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// latestBlocks builds a Put Block List that references each id from the Latest
// source list (the azblob default).
func latestBlocks(ids ...string) []driver.BlockListEntry {
	entries := make([]driver.BlockListEntry, len(ids))
	for i, id := range ids {
		entries[i] = driver.BlockListEntry{ID: id, List: driver.BlockListLatest}
	}

	return entries
}

func TestStageAndCommitBlockList(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))

	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "b1", []byte("foo")))
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "b2", []byte("bar")))

	info, err := m.CommitBlockList(ctx, "c1", "k1", latestBlocks("b1", "b2"), "text/plain", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(6), info.Size)

	obj, err := m.GetObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "foobar", string(obj.Data))
	assert.Equal(t, "text/plain", obj.Info.ContentType)
}

func TestStageBlockRefusesAnotherIDLength(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk)))
	require.NoError(t, m.CreateBucket(ctx, "c1"))

	refused := func(blob, id string) {
		t.Helper()

		err := m.StageBlock(ctx, "c1", blob, id, []byte("no"))
		assert.Equal(t, driver.BlobReasonInvalidBlobOrBlock, cerrors.ReasonOf(err), "id %q: %v", id, err)
	}

	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "YQ==", []byte("foo")))
	refused("k1", "YWJjZGVm")
	refused("k1", "YQ")

	// Another blob has its own length, and an ID sent again replaces its block.
	require.NoError(t, m.StageBlock(ctx, "c1", "k2", "YWJjZGVm", []byte("other")))
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "YQ==", []byte("new")))
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "Yg==", []byte("bar")))

	_, err := m.CommitBlockList(ctx, "c1", "k1", latestBlocks("YQ==", "Yg=="), "text/plain", nil, nil)
	require.NoError(t, err)

	obj, err := m.GetObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "newbar", string(obj.Data))

	// Only blocks that still wait for a commit count: neither committed ones nor
	// expired ones do.
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "YWJjZGVm", []byte("after commit")))
	refused("k1", "YQ==")
	clk.Advance(stagedBlockTTL + time.Second)
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "YQ==", []byte("after expiry")))
}

// blobOverwrites are the calls that replace the whole blob k1 in the container c1
// and with it drop its uncommitted blocks.
func blobOverwrites() map[string]func(ctx context.Context, m *Mock) error {
	return map[string]func(ctx context.Context, m *Mock) error{
		"put block blob": func(ctx context.Context, m *Mock) error {
			return m.PutObject(ctx, "c1", "k1", []byte("whole"), "text/plain", nil)
		},
		"put append blob": func(ctx context.Context, m *Mock) error {
			_, err := m.CreateAppendBlob(ctx, "c1", "k1", "text/plain", nil)

			return err
		},
		"put page blob": func(ctx context.Context, m *Mock) error {
			_, err := m.CreatePageBlob(ctx, "c1", "k1", 512, nil, nil)

			return err
		},
		"copy blob": func(ctx context.Context, m *Mock) error {
			if err := m.PutObject(ctx, "c1", "source", []byte("copied"), "text/plain", nil); err != nil {
				return err
			}

			return m.CopyObject(ctx, "c1", "k1", driver.CopySource{Bucket: "c1", Key: "source"})
		},
		"multipart upload": func(ctx context.Context, m *Mock) error {
			up, err := m.CreateMultipartUpload(ctx, "c1", "k1", "text/plain")
			if err != nil {
				return err
			}

			part, err := m.UploadPart(ctx, "c1", "k1", up.UploadID, 1, []byte("parts"))
			if err != nil {
				return err
			}

			return m.CompleteMultipartUpload(ctx, "c1", "k1", up.UploadID, []driver.UploadPart{*part})
		},
	}
}

// blockBlobOverwrites names the blobOverwrites that leave a block blob. Azure
// refuses Put Block on the other types.
func blockBlobOverwrites() []string {
	return []string{"put block blob", "copy blob", "multipart upload"}
}

// A new blob drops the uncommitted blocks of its name, so they neither fix the
// length of the next ID nor can be committed any more.
func TestOverwriteDropsStagedBlocks(t *testing.T) {
	for name, overwrite := range blobOverwrites() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m := newTestMock()
			require.NoError(t, m.CreateBucket(ctx, "c1"))

			require.NoError(t, m.StageBlock(ctx, "c1", "k1", "YQ==", []byte("old")))
			require.NoError(t, m.StageBlock(ctx, "c1", "k2", "YQ==", []byte("other blob")))
			require.NoError(t, overwrite(ctx, m))

			_, err := m.CommitBlockList(ctx, "c1", "k1", latestBlocks("YQ=="), "text/plain", nil, nil)
			require.Error(t, err)

			ctr, ok := m.containers.Get("c1")
			require.True(t, ok)

			_, staged := ctr.staging.Get("k1")
			assert.False(t, staged, "the new blob leaves no uncommitted blocks")

			// The blocks of another blob stay.
			_, err = m.CommitBlockList(ctx, "c1", "k2", latestBlocks("YQ=="), "text/plain", nil, nil)
			require.NoError(t, err)
		})
	}
}

// After a new block blob, the next Put Block can have an ID of another length.
func TestOverwriteAllowsAnotherBlockIDLength(t *testing.T) {
	for _, name := range blockBlobOverwrites() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m := newTestMock()
			require.NoError(t, m.CreateBucket(ctx, "c1"))

			require.NoError(t, m.StageBlock(ctx, "c1", "k1", "YQ==", []byte("old")))
			require.NoError(t, blobOverwrites()[name](ctx, m))
			require.NoError(t, m.StageBlock(ctx, "c1", "k1", "YWJjZGVm", []byte("new")))
		})
	}
}

// Two uploads at once with IDs of different lengths cannot both go in.
func TestStageBlockIDLengthHoldsForConcurrentUploads(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))

	for i := range 50 {
		blob := fmt.Sprintf("k%d", i)
		errs := make([]error, 2)

		var wg sync.WaitGroup
		for j, id := range []string{"YQ==", "YWJjZGVm"} {
			wg.Go(func() { errs[j] = m.StageBlock(ctx, "c1", blob, id, []byte("x")) })
		}

		wg.Wait()
		assert.NotEqual(t, errs[0] == nil, errs[1] == nil, "blob %s: %v", blob, errs)
	}
}

func TestPutBlockBlobContentPropertiesRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))

	props := &driver.BlobProperties{
		ContentType: "text/plain", ContentEncoding: "gzip", CacheControl: "no-cache",
		ContentLanguage: "en-US", ContentDisposition: "attachment",
	}

	info, err := m.PutBlockBlob(ctx, "c1", "k1", []byte("payload"), props, nil)
	require.NoError(t, err)
	assert.Equal(t, "gzip", info.ContentEncoding)
	assert.Equal(t, "no-cache", info.CacheControl)
	assert.Equal(t, "en-US", info.ContentLanguage)
	assert.Equal(t, "attachment", info.ContentDisposition)

	obj, err := m.GetObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "payload", string(obj.Data))
	assert.Equal(t, "gzip", obj.Info.ContentEncoding)
	assert.Equal(t, "en-US", obj.Info.ContentLanguage)
	assert.Equal(t, "attachment", obj.Info.ContentDisposition)
	assert.Equal(t, "no-cache", obj.Info.CacheControl)
}

func TestCommitBlockListReferencesCommittedBlocks(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))

	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "b1", []byte("foo")))
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "b2", []byte("bar")))

	_, err := m.CommitBlockList(ctx, "c1", "k1", latestBlocks("b1", "b2"), "text/plain", nil, nil)
	require.NoError(t, err)

	// Stage one new block, then re-commit the two already-committed blocks
	// (referenced from the Committed source list) plus the new one.
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "b3", []byte("baz")))

	entries := []driver.BlockListEntry{
		{ID: "b1", List: driver.BlockListCommitted},
		{ID: "b2", List: driver.BlockListCommitted},
		{ID: "b3", List: driver.BlockListUncommitted},
	}

	info, err := m.CommitBlockList(ctx, "c1", "k1", entries, "text/plain", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(9), info.Size)

	obj, err := m.GetObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "foobarbaz", string(obj.Data))
}

func TestCommitBlockListContentProperties(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "b1", []byte("foo")))

	props := &driver.BlobProperties{ContentEncoding: "gzip", CacheControl: "max-age=42"}

	info, err := m.CommitBlockList(ctx, "c1", "k1", latestBlocks("b1"), "text/plain", props, nil)
	require.NoError(t, err)
	assert.Equal(t, "gzip", info.ContentEncoding)
	assert.Equal(t, "max-age=42", info.CacheControl)

	head, err := m.HeadObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "gzip", head.ContentEncoding)
	assert.Equal(t, "max-age=42", head.CacheControl)
}

func TestCommitBlockListMissingBlock(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))
	require.NoError(t, m.StageBlock(ctx, "c1", "k1", "b1", []byte("foo")))

	_, err := m.CommitBlockList(ctx, "c1", "k1", latestBlocks("b1", "missing"), "", nil, nil)

	requireOpError(t, err, cerrors.InvalidArgument, driver.BlobReasonInvalidBlockList)
}

func TestSetBlobMetadataPreservesContent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))
	require.NoError(t, m.PutObject(ctx, "c1", "k1", []byte("payload"), "text/plain", nil))

	before, err := m.HeadObject(ctx, "c1", "k1")
	require.NoError(t, err)

	info, err := m.SetBlobMetadata(ctx, "c1", "k1", map[string]string{"a": "b"})
	require.NoError(t, err)
	assert.NotEqual(t, before.ETag, info.ETag, "metadata update must change the ETag")

	obj, err := m.GetObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "payload", string(obj.Data))
	assert.Equal(t, "b", obj.Info.Metadata["a"])
}

func TestAppendBlockRequiresAppendBlob(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))
	require.NoError(t, m.PutObject(ctx, "c1", "k1", []byte("block"), "text/plain", nil))

	_, _, _, err := m.AppendBlock(ctx, "c1", "k1", []byte("more"))

	requireOpError(t, err, cerrors.FailedPrecondition, driver.BlobReasonInvalidBlobType)
}

func TestAppendBlobLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))

	_, err := m.CreateAppendBlob(ctx, "c1", "k1", "text/plain", nil)
	require.NoError(t, err)

	offset, count, _, err := m.AppendBlock(ctx, "c1", "k1", []byte("one"))
	require.NoError(t, err)
	assert.Equal(t, int64(0), offset)
	assert.Equal(t, 1, count)

	offset, count, _, err = m.AppendBlock(ctx, "c1", "k1", []byte("two"))
	require.NoError(t, err)
	assert.Equal(t, int64(3), offset)
	assert.Equal(t, 2, count)

	obj, err := m.GetObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "onetwo", string(obj.Data))
	assert.Equal(t, blobTypeAppend, obj.Info.BlobType)
}

func TestSnapshotSurvivesOverwrite(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "c1"))
	require.NoError(t, m.PutObject(ctx, "c1", "k1", []byte("v1"), "text/plain", nil))

	// Two snapshots at the same (fake) instant must get distinct IDs.
	id1, _, err := m.CreateBlobSnapshot(ctx, "c1", "k1")
	require.NoError(t, err)
	id2, _, err := m.CreateBlobSnapshot(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.NotEqual(t, id1, id2)

	require.NoError(t, m.PutObject(ctx, "c1", "k1", []byte("v2"), "text/plain", nil))

	snap, err := m.GetBlobSnapshot(ctx, "c1", "k1", id1)
	require.NoError(t, err)
	assert.Equal(t, "v1", string(snap.Data), "snapshot must survive base overwrite")

	base, err := m.GetObject(ctx, "c1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "v2", string(base.Data))
}
