package composer

import (
	"context"
	"fmt"
	"sync"
	"testing"

	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
)

// TestConcurrentUpdateEnvironment updates the labels and the node count of one
// environment while a third goroutine reads it and scribbles on what it got. A
// stored value is never written in place and a caller only gets copies, so the
// race detector must stay quiet and neither update may lose its last write.
func TestConcurrentUpdateEnvironment(t *testing.T) {
	const writes = 50

	m, ctx := newMock(t), context.Background()
	if _, _, err := m.CreateEnvironment(ctx, createCfg()); err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	update := func(mask string, n int) {
		env, _, err := m.UpdateEnvironment(ctx, "proj", "us-central1", "analytics",
			&cdriver.EnvironmentConfig{NodeCount: int64(n)}, map[string]string{"n": fmt.Sprint(n)}, []string{mask})
		if err != nil {
			t.Errorf("UpdateEnvironment: %v", err)
			return
		}

		clear(env.Labels)
	}

	var wg sync.WaitGroup

	for _, mask := range []string{"labels", "config.nodecount"} {
		wg.Go(func() {
			for n := range writes {
				update(mask, n)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			env, err := m.GetEnvironment(ctx, "proj", "us-central1", "analytics")
			if err != nil {
				t.Errorf("GetEnvironment: %v", err)
				return
			}

			clear(env.Labels)
			clear(env.Config.Other)
			env.Config.SoftwareConfig.ImageVersion = "scribble"
		}
	})

	wg.Wait()

	env, err := m.GetEnvironment(ctx, "proj", "us-central1", "analytics")
	if err != nil {
		t.Fatalf("GetEnvironment: %v", err)
	}

	if env.Labels["n"] != fmt.Sprint(writes-1) || env.Config.NodeCount != writes-1 {
		t.Errorf("labels = %v, node count = %d, want both %d", env.Labels, env.Config.NodeCount, writes-1)
	}

	if env.Config.SoftwareConfig.ImageVersion == "scribble" || len(env.Config.Other) == 0 {
		t.Errorf("a reader changed the stored config: %+v", env.Config)
	}
}
