package s3

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestListPartsConcurrentWithUploadPart exercises ListParts against concurrent
// UploadPart writes on the same upload (as the SDK's manager.Uploader does).
// Run with -race it proves the parts map is synchronized; without the mutex it
// trips "concurrent map iteration and map write".
func TestListPartsConcurrentWithUploadPart(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	const bucket = "race"
	if err := m.CreateBucket(ctx, bucket); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	up, err := m.CreateMultipartUpload(ctx, bucket, "key", "")
	if err != nil {
		t.Fatalf("CreateMultipartUpload: %v", err)
	}
	uploadID := up.UploadID

	const n = 50
	var wg sync.WaitGroup
	for i := 1; i <= n; i++ {
		wg.Add(2)
		go func(pn int) {
			defer wg.Done()
			_, _ = m.UploadPart(ctx, bucket, "key", uploadID, pn, []byte(strconv.Itoa(pn)))
		}(i)
		go func() {
			defer wg.Done()
			_, _ = m.ListParts(ctx, bucket, "key", uploadID)
		}()
	}
	wg.Wait()

	parts, err := m.ListParts(ctx, bucket, "key", uploadID)
	if err != nil {
		t.Fatalf("ListParts: %v", err)
	}
	if len(parts) != n {
		t.Fatalf("final parts = %d, want %d", len(parts), n)
	}
}

// TestBucketConfigConcurrentWithSnapshot rewrites every bucket configuration
// value (tags, lifecycle, policy, CORS, encryption, notifications) while other
// goroutines read them and export the state, as serve does under load. Under
// -race it proves the configuration is written and read through the config Cell.
func TestBucketConfigConcurrentWithSnapshot(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	const bucket = "race-config"
	if err := m.CreateBucket(ctx, bucket); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	const n = 50

	var wg sync.WaitGroup

	for i := range n {
		v := strconv.Itoa(i)

		wg.Go(func() {
			_ = m.PutBucketTagging(ctx, bucket, map[string]string{"n": v})
			_ = m.PutLifecycleConfig(ctx, bucket, driver.LifecycleConfig{Rules: []driver.LifecycleRule{{ID: v}}})
			_ = m.PutBucketPolicy(ctx, bucket, driver.BucketPolicy{Version: v})
			_ = m.PutCORSConfig(ctx, bucket, driver.CORSConfig{})
			_ = m.PutEncryptionConfig(ctx, bucket, driver.EncryptionConfig{Algorithm: v})
			_ = m.PutBucketNotification(ctx, bucket, []driver.BucketNotification{{ID: v}})
		})
		wg.Go(func() {
			_, _ = m.GetBucketTagging(ctx, bucket)
			_, _ = m.GetLifecycleConfig(ctx, bucket)
			_, _ = m.EvaluateLifecycle(ctx, bucket)
			_, _ = m.GetBucketPolicy(ctx, bucket)
			_, _ = m.GetCORSConfig(ctx, bucket)
			_, _ = m.GetEncryptionConfig(ctx, bucket)
			_, _ = m.GetBucketNotification(ctx, bucket)

			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Errorf("Snapshot: %v", err)
			}
		})
	}

	wg.Wait()

	tags, err := m.GetBucketTagging(ctx, bucket)
	if err != nil || len(tags) != 1 {
		t.Fatalf("GetBucketTagging = %v, %v; want one tag", tags, err)
	}
}
