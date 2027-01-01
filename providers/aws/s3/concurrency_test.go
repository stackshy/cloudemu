package s3

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestConcurrentBucketRaceFree writes bucket tags and objects on one bucket
// while other goroutines read them. The bucket's configuration and versions
// are copied on write, so the race detector must stay quiet and no write may
// be lost.
func TestConcurrentBucketRaceFree(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if err := m.CreateBucket(ctx, "hot"); err != nil {
		t.Fatalf("create bucket: %v", err)
	}

	const workers, iterations = 8, 25

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				key := fmt.Sprintf("w%d/k%d", w, i)
				if err := m.PutObject(ctx, "hot", key, []byte("x"), "text/plain", nil); err != nil {
					t.Errorf("put %s: %v", key, err)
					return
				}

				_ = m.PutBucketTagging(ctx, "hot", map[string]string{"writer": fmt.Sprint(w)})
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.GetBucketTagging(ctx, "hot")
				_, _ = m.ListObjects(ctx, "hot", driver.ListOptions{})
			}
		}()
	}

	wg.Wait()

	res, err := m.ListObjects(ctx, "hot", driver.ListOptions{MaxKeys: workers * iterations})
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(res.Objects) != workers*iterations {
		t.Fatalf("objects = %d, want %d", len(res.Objects), workers*iterations)
	}
}
