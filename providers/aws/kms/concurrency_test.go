package kms_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

// TestConcurrentKeyTagsAndDescription tags and redescribes one key from
// several goroutines while others read it. A stored key is never written in
// place, so the race detector must stay quiet and no tag may be lost.
func TestConcurrentKeyTagsAndDescription(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	key, err := m.CreateKey(ctx, driver.CreateKeyInput{})
	if err != nil {
		t.Fatalf("create key: %v", err)
	}

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagResource(ctx, key.KeyID, map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}

				if err := m.UpdateKeyDescription(ctx, key.KeyID, fmt.Sprintf("d%d", i)); err != nil {
					t.Errorf("update description: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.DescribeKey(ctx, key.KeyID)
				_, _ = m.ListResourceTags(ctx, key.KeyID)
			}
		}()
	}

	wg.Wait()

	tags, err := m.ListResourceTags(ctx, key.KeyID)
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}

	if len(tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(tags), workers*iterations)
	}
}
