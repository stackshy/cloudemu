package appsync_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

// TestConcurrentAPIKeysAndTags adds API keys to and tags one GraphQL API from
// several goroutines while others read it. A stored API is never written in
// place, so the race detector must stay quiet and no key or tag may be lost.
func TestConcurrentAPIKeysAndTags(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	api := createAPI(t, m, "hot")

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagResource(ctx, api.ARN, map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}

				if _, err := m.CreateAPIKey(ctx, &driver.CreateAPIKeyInput{APIID: api.APIID}); err != nil {
					t.Errorf("create API key: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetGraphqlAPI(ctx, api.APIID)
				_, _, _ = m.ListAPIKeys(ctx, api.APIID, driver.Page{})
			}
		}()
	}

	wg.Wait()

	tags, err := m.ListTagsForResource(ctx, api.ARN)
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}

	if len(tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(tags), workers*iterations)
	}

	keys := 0

	for page := (driver.Page{MaxResults: 25}); ; {
		out, next, err := m.ListAPIKeys(ctx, api.APIID, page)
		if err != nil {
			t.Fatalf("list API keys: %v", err)
		}

		keys += len(out)

		if next == "" {
			break
		}

		page.NextToken = next
	}

	if keys != workers*iterations {
		t.Fatalf("API keys = %d, want %d", keys, workers*iterations)
	}
}
