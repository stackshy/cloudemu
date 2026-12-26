package bigquery

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// TestConcurrentTables creates tables in one dataset and patches it from several
// goroutines while others read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentTables(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if _, err := m.InsertDataset(ctx, "p", &driver.Dataset{DatasetID: "race"}); err != nil {
		t.Fatalf("insert dataset: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.InsertTable(ctx, "p", "race", &driver.Table{TableID: fmt.Sprintf("t%d_%d", w, i)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				desc := fmt.Sprint(i)
				if _, err := m.UpdateDataset(ctx, "p", "race", &driver.DatasetPatch{Description: &desc}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetDataset(ctx, "p", "race")
				_, _ = m.ListTables(ctx, "p", "race")
			}
		}()
	}

	wg.Wait()

	tables, err := m.ListTables(ctx, "p", "race")
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}

	if got := len(tables); got != workers*iterations {
		t.Fatalf("tables = %d, want %d", got, workers*iterations)
	}
}
