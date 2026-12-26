package blobstorage

import (
	"context"
	"errors"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	stagedContainer = "staged"
	stagedBlob      = "blob.txt"
)

func stageBlock(t *testing.T, m *Mock, id, data string) {
	t.Helper()

	if err := m.StageBlock(context.Background(), stagedContainer, stagedBlob, id, []byte(data)); err != nil {
		t.Fatalf("StageBlock %s: %v", id, err)
	}
}

func commitLatest(m *Mock, ids ...string) error {
	entries := make([]driver.BlockListEntry, 0, len(ids))
	for _, id := range ids {
		entries = append(entries, driver.BlockListEntry{ID: id, List: driver.BlockListLatest})
	}

	_, err := m.CommitBlockList(context.Background(), stagedContainer, stagedBlob, entries, "text/plain", nil, nil)

	return err
}

func wantBlob(t *testing.T, m *Mock, want string) {
	t.Helper()

	obj, err := m.GetObject(context.Background(), stagedContainer, stagedBlob)
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}

	if string(obj.Data) != want {
		t.Fatalf("blob = %q, want %q", obj.Data, want)
	}
}

// TestStagedBlocksSnapshot commits, after a restore, a list that names a block
// staged and a block committed before it.
func TestStagedBlocksSnapshot(t *testing.T) {
	ctx := context.Background()
	src, _ := newMock()

	if err := src.CreateBucket(ctx, stagedContainer); err != nil {
		t.Fatal(err)
	}

	stageBlock(t, src, "a", "committed,")

	if err := commitLatest(src, "a"); err != nil {
		t.Fatal(err)
	}

	stageBlock(t, src, "b", "staged")

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	dst, _ := newMock()
	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	_, uncommitted, err := dst.GetBlockList(ctx, stagedContainer, stagedBlob)
	if err != nil || len(uncommitted) != 1 || uncommitted[0].Name != "b" || uncommitted[0].Size != 6 {
		t.Fatalf("uncommitted blocks after restore = %+v, %v", uncommitted, err)
	}

	if err := commitLatest(dst, "a", "b"); err != nil {
		t.Fatalf("commit after restore: %v", err)
	}

	wantBlob(t, dst, "committed,staged")
}

// TestStagedBlocksExpire checks that uncommitted blocks live 7 days after the
// last Put Block, also across a restore.
func TestStagedBlocksExpire(t *testing.T) {
	ctx := context.Background()
	m, clock := newMock()

	if err := m.CreateBucket(ctx, stagedContainer); err != nil {
		t.Fatal(err)
	}

	stageBlock(t, m, "a", "a")
	clock.Advance(stagedBlockTTL - time.Second)
	stageBlock(t, m, "b", "b") // keeps block a for another 7 days
	clock.Advance(stagedBlockTTL - time.Second)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	clock.Advance(time.Second)

	if err := m.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	var opErr *driver.BlobOpError
	if err := commitLatest(m, "a", "b"); !errors.As(err, &opErr) || opErr.Code != "InvalidBlockList" {
		t.Fatalf("commit of expired blocks = %v, want InvalidBlockList", err)
	}

	if _, _, err := m.GetBlockList(ctx, stagedContainer, stagedBlob); !cerrors.IsNotFound(err) {
		t.Fatalf("GetBlockList of expired blocks = %v, want NotFound", err)
	}

	stageBlock(t, m, "c", "c")

	if err := commitLatest(m, "a"); err == nil {
		t.Fatal("a new Put Block brought an expired block back")
	}

	if err := commitLatest(m, "c"); err != nil {
		t.Fatal(err)
	}

	wantBlob(t, m, "c")
}
