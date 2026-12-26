package mysqlflex

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestConcurrentServerUpdates modifies one server and adds databases to it from
// several goroutines while others read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentServerUpdates(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateInstance(ctx, driver.InstanceConfig{ID: "race", MasterUsername: "admin", MasterUserPassword: "Passw0rd!"}); err != nil {
		t.Fatalf("create server: %v", err)
	}

	base, err := m.ListDatabases(ctx, "race")
	if err != nil {
		t.Fatalf("list databases: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.CreateDatabase(ctx, driver.DatabaseConfig{Server: "race", Name: fmt.Sprintf("db%d_%d", w, i)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if _, err := m.ModifyInstance(ctx, "race", driver.ModifyInstanceInput{Tags: map[string]string{"n": fmt.Sprint(i)}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.DescribeInstances(ctx, []string{"race"})
				_, _ = m.ListDatabases(ctx, "race")
			}
		}()
	}

	wg.Wait()

	dbs, err := m.ListDatabases(ctx, "race")
	if err != nil {
		t.Fatalf("list databases: %v", err)
	}

	if got := len(dbs) - len(base); got != workers*iterations {
		t.Fatalf("databases = %d, want %d", got, workers*iterations)
	}
}
