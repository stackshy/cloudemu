package wafv2

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

// TestConcurrentWebACLTags tags one web ACL from several goroutines while
// others read it. A stored web ACL is never written in place, so the race
// detector must stay quiet and no tag may be lost.
func TestConcurrentWebACLTags(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	acl, err := m.CreateWebACL(ctx, driver.CreateWebACLInput{Name: "hot", Scope: driver.ScopeRegional})
	if err != nil {
		t.Fatalf("create web ACL: %v", err)
	}

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagResource(ctx, acl.ARN, map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetWebACL(ctx, driver.Ref{Scope: driver.ScopeRegional, ID: acl.ID, Name: acl.Name})
				_, _, _ = m.ListTagsForResource(ctx, acl.ARN)
			}
		}()
	}

	wg.Wait()

	_, tags, err := m.ListTagsForResource(ctx, acl.ARN)
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}

	if len(tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(tags), workers*iterations)
	}
}
