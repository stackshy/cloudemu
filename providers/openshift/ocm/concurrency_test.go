package ocm_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

// TestConcurrentClusters creates and deletes clusters from several goroutines
// while others change the properties the reads returned and save the state. A
// returned cluster is a copy, so the race detector must stay quiet and every
// kept cluster reads back whole.
func TestConcurrentClusters(t *testing.T) {
	ctx := context.Background()
	m := ocm.New(config.NewOptions())

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				name := fmt.Sprintf("c%d-%d", w, i)

				c, err := m.CreateCluster(ctx, driver.ClusterInput{Name: name, Properties: map[string]string{"name": name}})
				if err != nil {
					t.Errorf("create: %v", err)
					return
				}

				if i%2 == 1 {
					if err := m.DeleteCluster(ctx, c.ID); err != nil {
						t.Errorf("delete: %v", err)
					}
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				for _, c := range m.ListClusters(ctx) {
					c.Properties["name"] = "changed"
				}

				if _, err := m.Snapshot(ctx, snapshot.Options{}); err != nil {
					t.Errorf("snapshot: %v", err)
				}
			}
		}()
	}

	wg.Wait()

	clusters := m.ListClusters(ctx)
	if want := workers * (iterations + 1) / 2; len(clusters) != want {
		t.Errorf("clusters = %d, want %d", len(clusters), want)
	}

	for i := range clusters {
		if got := clusters[i].Properties["name"]; got != clusters[i].Name {
			t.Errorf("cluster %s: property name = %q", clusters[i].Name, got)
		}
	}
}
