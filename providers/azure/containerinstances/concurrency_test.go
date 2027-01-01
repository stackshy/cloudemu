package containerinstances

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestConcurrentGroupTags replaces the tags of one container group from several
// goroutines while others read it. A stored group is never written in place, so
// the race detector must stay quiet.
func TestConcurrentGroupTags(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	cfg := driver.ContainerGroupConfig{
		Name: "race", Containers: []driver.ContainerConfig{{Name: "app", Image: "nginx"}}, Scope: scope.Scope{ResourceGroup: "rg"},
	}
	if _, err := m.CreateContainerGroup(ctx, cfg); err != nil {
		t.Fatalf("create container group: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.UpdateContainerGroupTags(ctx, "", "rg", "race", map[string]string{"n": fmt.Sprintf("%d-%d", w, i)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				if g, err := m.GetContainerGroup(ctx, "", "rg", "race"); err == nil {
					_ = len(g.Tags["n"])
				}
			}
		}()
	}

	wg.Wait()

	g, err := m.GetContainerGroup(ctx, "", "rg", "race")
	if err != nil || g.Tags["n"] == "" {
		t.Fatalf("container group = %+v, %v, want the last tag", g, err)
	}
}
