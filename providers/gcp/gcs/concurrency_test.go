package gcs

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestConcurrentBucketWrites overwrites and deletes objects of one versioned
// bucket and edits its settings from several goroutines while others read them.
// A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentBucketWrites(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	if err := m.CreateBucket(ctx, "race"); err != nil {
		t.Fatalf("create bucket: %v", err)
	}

	if err := m.SetBucketVersioning(ctx, "race", true); err != nil {
		t.Fatalf("enable versioning: %v", err)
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
				if err := m.PutObject(ctx, "race", "k", []byte(fmt.Sprint(n)), "text/plain", nil); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if _, err := m.UploadPart(ctx, "race", "big", up.UploadID, n, []byte("part")); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.TouchBucket(ctx, "race"); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.PutObjectTagging(ctx, "race", "k", map[string]string{"n": fmt.Sprint(n)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if _, err := m.SetACLGCS(ctx, "race", aclScopeBucket, "", aclModeInsert, []byte(fmt.Sprintf(`{"entity":"user-%d@example.com","role":"READER"}`, n))); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetObject(ctx, "race", "k")
				_, _ = m.ListObjectGenerations(ctx, "race", driver.ListOptions{MaxKeys: 1000})
				_, _ = m.ListACLGCS(ctx, "race", aclScopeBucket, "")
				_, _ = m.ListParts(ctx, "race", "big", up.UploadID)
				_, _ = snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
			}
		}()
	}

	wg.Wait()

	gens, err := m.ListObjectGenerations(ctx, "race", driver.ListOptions{MaxKeys: 1000})
	if err != nil {
		t.Fatalf("list generations: %v", err)
	}

	if got := len(gens.Objects); got != workers*iterations {
		t.Fatalf("generations = %d, want %d", got, workers*iterations)
	}

	parts, err := m.ListParts(ctx, "race", "big", up.UploadID)
	if err != nil {
		t.Fatalf("list parts: %v", err)
	}

	if got := len(parts); got != workers*iterations {
		t.Fatalf("parts = %d, want %d", got, workers*iterations)
	}

	attrs, err := m.BucketAttrsGCS(ctx, "race")
	if err != nil {
		t.Fatalf("bucket attributes: %v", err)
	}

	if got := int(attrs.Metageneration) - 1; got != workers*iterations {
		t.Fatalf("metageneration bumps = %d, want %d", got, workers*iterations)
	}

	s, err := m.settingsOf("race")
	if err != nil {
		t.Fatalf("bucket settings: %v", err)
	}

	if got := len(s.acl) - len(projectPrivateACL(fallbackProjectNumber)); got != workers*iterations {
		t.Fatalf("ACL entries = %d, want %d", got, workers*iterations)
	}
}
