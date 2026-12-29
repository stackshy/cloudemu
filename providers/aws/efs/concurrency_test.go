package efs_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/efs/driver"
)

// TestConcurrentFileSystemRaceFree tags and reconfigures one file system while
// other goroutines describe it. A stored file system is never written in
// place, so the race detector must stay quiet and no tag may be lost.
func TestConcurrentFileSystemRaceFree(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	fs, err := m.CreateFileSystem(ctx, driver.CreateFileSystemInput{CreationToken: "hot"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	const workers, iterations = 8, 25

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				if err := m.TagResource(ctx, fs.FileSystemID, map[string]string{fmt.Sprintf("k%d", w): fmt.Sprint(i)}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}

				_, _ = m.PutLifecycleConfiguration(ctx, fs.FileSystemID, nil)
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.DescribeFileSystems(ctx, fs.FileSystemID, "")
				_, _ = m.ListTagsForResource(ctx, fs.FileSystemID)
			}
		}()
	}

	wg.Wait()

	tags, err := m.ListTagsForResource(ctx, fs.FileSystemID)
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}

	if len(tags) != workers {
		t.Fatalf("tags = %d, want %d", len(tags), workers)
	}
}
