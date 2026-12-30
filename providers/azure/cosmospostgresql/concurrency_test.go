package cosmospostgresql

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
)

// TestConcurrentClusterUpdates updates one cluster from several goroutines
// while others read it. A stored cluster is never written in place, so the race
// detector must stay quiet.
func TestConcurrentClusterUpdates(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, _, err := m.CreateOrUpdateCluster(ctx, driver.CreateClusterConfig{ResourceGroup: "rg", Name: "race", Location: "eastus"})
	if err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.UpdateCluster(ctx, "rg", "race", driver.ClusterPatch{Tags: map[string]string{"n": fmt.Sprintf("%d-%d", w, i)}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				if c, err := m.GetCluster(ctx, "rg", "race"); err == nil {
					_ = len(c.Tags["n"])
				}
			}
		}()
	}

	wg.Wait()

	c, err := m.GetCluster(ctx, "rg", "race")
	if err != nil || c.Tags["n"] == "" {
		t.Fatalf("cluster = %+v, %v, want the last tag", c, err)
	}
}
