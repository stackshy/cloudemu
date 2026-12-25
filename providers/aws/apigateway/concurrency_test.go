package apigateway_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
)

// TestConcurrentResourcesAndTags adds resources to and tags one REST API from
// several goroutines while others read it. A stored API is never written in
// place, so the race detector must stay quiet and no resource or tag may be
// lost.
func TestConcurrentResourcesAndTags(t *testing.T) {
	m := newMock(t)

	api, err := m.CreateRestAPI(ctx(), &driver.CreateRestAPIInput{Name: "hot"})
	if err != nil {
		t.Fatalf("create REST API: %v", err)
	}

	apiARN := "arn:aws:apigateway:us-east-1::/restapis/" + api.ID

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagResource(ctx(), apiARN, map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}

				if _, err := m.CreateResource(ctx(), api.ID, api.RootResourceID, fmt.Sprintf("p%d-%d", w, i)); err != nil {
					t.Errorf("create resource: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetResources(ctx(), api.ID)
				_, _ = m.GetTags(ctx(), apiARN)
			}
		}()
	}

	wg.Wait()

	tags, err := m.GetTags(ctx(), apiARN)
	if err != nil {
		t.Fatalf("get tags: %v", err)
	}

	if len(tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(tags), workers*iterations)
	}

	res, err := m.GetResources(ctx(), api.ID)
	if err != nil {
		t.Fatalf("get resources: %v", err)
	}

	if len(res) != workers*iterations+1 {
		t.Fatalf("resources = %d, want %d", len(res), workers*iterations+1)
	}
}
