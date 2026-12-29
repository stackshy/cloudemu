package blobstorage

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// TestConcurrentContainerAndBlobWrites uploads parts, stages blocks and edits
// the settings of one container from several goroutines while others read them.
// A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentContainerAndBlobWrites(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if err := m.CreateBucket(ctx, "race"); err != nil {
		t.Fatalf("create container: %v", err)
	}

	if err := m.PutObject(ctx, "race", "blob", []byte("x"), "text/plain", nil); err != nil {
		t.Fatalf("put blob: %v", err)
	}

	up, err := m.CreateMultipartUpload(ctx, "race", "big", "text/plain")
	if err != nil {
		t.Fatalf("create upload: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				n := w*iterations + i + 1
				if _, err := m.UploadPart(ctx, "race", "big", up.UploadID, n, []byte("part")); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.StageBlock(ctx, "race", "staged", fmt.Sprintf("%04d", n), []byte("block")); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.PutBucketTagging(ctx, "race", map[string]string{"n": fmt.Sprint(n)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.PutObjectTagging(ctx, "race", "blob", map[string]string{"n": fmt.Sprint(n)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.ListParts(ctx, "race", "big", up.UploadID)
				_, _ = m.GetBucketTagging(ctx, "race")
				_, _ = m.GetObjectTagging(ctx, "race", "blob")
				_, _ = m.GetObject(ctx, "race", "blob")
			}
		}()
	}

	wg.Wait()

	parts, err := m.ListParts(ctx, "race", "big", up.UploadID)
	if err != nil {
		t.Fatalf("list parts: %v", err)
	}

	if got := len(parts); got != workers*iterations {
		t.Fatalf("parts = %d, want %d", got, workers*iterations)
	}

	_, staged, err := m.GetBlockList(ctx, "race", "staged")
	if err != nil {
		t.Fatalf("get block list: %v", err)
	}

	if got := len(staged); got != workers*iterations {
		t.Fatalf("staged blocks = %d, want %d", got, workers*iterations)
	}
}
