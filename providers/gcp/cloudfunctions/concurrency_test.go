package cloudfunctions

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestConcurrentVersions publishes versions of one function from several
// goroutines while others list them. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentVersions(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: "race", Runtime: "go126", Handler: "main"}); err != nil {
		t.Fatalf("create function: %v", err)
	}

	base, err := m.ListVersions(ctx, "race")
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.PublishVersion(ctx, "race", fmt.Sprintf("v%d-%d", w, i)); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.PutFunctionConcurrency(ctx, driver.ConcurrencyConfig{FunctionName: "race", ReservedConcurrentExecutions: i + 1}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.ListVersions(ctx, "race")
				_, _ = m.GetFunction(ctx, "race")
			}
		}()
	}

	wg.Wait()

	versions, err := m.ListVersions(ctx, "race")
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}

	if got := len(versions) - len(base); got != workers*iterations {
		t.Fatalf("versions = %d, want %d", got, workers*iterations)
	}
}
