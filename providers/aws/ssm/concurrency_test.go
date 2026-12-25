package ssm_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/ssm"
	"github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
)

// TestConcurrentParameterOverwriteAndTags overwrites and tags one parameter
// from several goroutines while others read it. A stored parameter is never
// written in place, so the race detector must stay quiet and no version or
// tag may be lost.
func TestConcurrentParameterOverwriteAndTags(t *testing.T) {
	ctx := context.Background()
	m := ssm.New(config.NewOptions())

	if _, _, err := m.PutParameter(ctx, driver.PutConfig{Name: "/hot", Value: "v0", Type: "String"}); err != nil {
		t.Fatalf("put parameter: %v", err)
	}

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagParameter(ctx, "/hot", map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}

				cfg := driver.PutConfig{Name: "/hot", Value: fmt.Sprintf("v%d-%d", w, i), Type: "String", Overwrite: true}
				if _, _, err := m.PutParameter(ctx, cfg); err != nil {
					t.Errorf("overwrite: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetParameter(ctx, "/hot", false)
				_, _ = m.GetParameterHistory(ctx, "/hot", false)
				_, _ = m.ListParameterTags(ctx, "/hot")
			}
		}()
	}

	wg.Wait()

	tags, err := m.ListParameterTags(ctx, "/hot")
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}

	if len(tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(tags), workers*iterations)
	}

	p, err := m.GetParameter(ctx, "/hot", false)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if p.Version != workers*iterations+1 {
		t.Fatalf("version = %d, want %d", p.Version, workers*iterations+1)
	}
}
