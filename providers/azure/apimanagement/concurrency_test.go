package apimanagement_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// TestConcurrentChildResources creates products of one service from several
// goroutines while others list them. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentChildResources(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()

	create(t, m, "res1")

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				name := fmt.Sprintf("p%d-%d", w, i)
				if _, _, err := put(m, "products", name, `{"displayName":"`+name+`"}`, false); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.ListProducts(ctx, sub, rg, "res1")
				_, _ = m.GetService(ctx, sub, rg, "res1")
			}
		}()
	}

	wg.Wait()

	products, err := m.ListProducts(ctx, sub, rg, "res1")
	if err != nil {
		t.Fatalf("list products: %v", err)
	}

	if got := len(products); got < workers*iterations {
		t.Fatalf("products = %d, want at least %d", got, workers*iterations)
	}
}
