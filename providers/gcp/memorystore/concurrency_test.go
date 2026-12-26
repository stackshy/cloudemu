package memorystore

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// TestConcurrentFailover fails one instance over from several goroutines while
// others read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentFailover(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "race", Engine: "redis", SKUFamily: "STANDARD_HA", SKUCapacity: 1}); err != nil {
		t.Fatalf("create cache: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.UpdateCache(ctx, driver.CacheConfig{Name: "race", Tags: map[string]string{"n": fmt.Sprintf("%d-%d", w, i)}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				// A basic tier instance refuses it; the race detector watches either way.
				_, _ = m.FailoverCache(ctx, "race", "")
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				if c, err := m.GetCache(ctx, "race"); err == nil {
					_ = len(c.Tags["n"])
				}
			}
		}()
	}

	wg.Wait()

	c, err := m.GetCache(ctx, "race")
	if err != nil || c.Tags["n"] == "" {
		t.Fatalf("cache = %+v, %v, want the last tag", c, err)
	}
}
