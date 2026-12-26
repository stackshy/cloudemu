package predefinedtags

import (
	"fmt"
	"sync"
	"testing"
)

// TestConcurrentTagValues adds values to one tag name from several goroutines
// while others list it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentTagValues(t *testing.T) {
	m := New()

	if _, _, err := m.CreateOrUpdateTagName(t.Context(), "sub", "env"); err != nil {
		t.Fatalf("create name: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, _, err := m.CreateOrUpdateTagValue(t.Context(), "sub", "env", fmt.Sprintf("v%d-%d", w, i)); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				if _, err := m.ListTagNames(t.Context(), "sub"); err != nil {
					t.Errorf("list: %v", err)
					return
				}
			}
		}()
	}

	wg.Wait()

	names, err := m.ListTagNames(t.Context(), "sub")
	if err != nil || len(names) != 1 {
		t.Fatalf("names = %d, want 1", len(names))
	}

	if got := len(names[0].Values); got != workers*iterations {
		t.Fatalf("values = %d, want %d", got, workers*iterations)
	}
}
