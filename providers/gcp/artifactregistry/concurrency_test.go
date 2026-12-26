package artifactregistry

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// TestConcurrentImageTags tags one image from several goroutines while others
// read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentImageTags(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.CreateRepository(ctx, driver.RepositoryConfig{Name: "race"}); err != nil {
		t.Fatalf("create repository: %v", err)
	}

	if _, err := m.PutImage(ctx, &driver.ImageManifest{Repository: "race", Tag: "base", Digest: "sha256:race", SizeBytes: 1}); err != nil {
		t.Fatalf("put image: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagImage(ctx, "race", "base", fmt.Sprintf("t%d-%d", w, i)); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.ListImages(ctx, "race")
				_, _ = m.GetRepository(ctx, "race")
			}
		}()
	}

	wg.Wait()

	images, err := m.ListImages(ctx, "race")
	if err != nil || len(images) != 1 {
		t.Fatalf("list images = %v, %v, want one image", images, err)
	}

	if got := len(images[0].Tags) - 1; got != workers*iterations {
		t.Fatalf("tags = %d, want %d", got, workers*iterations)
	}
}
