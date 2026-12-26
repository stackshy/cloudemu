package virtualmachines

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestConcurrentScalingGroup resizes one scaling group from several goroutines
// while others read it. A stored group is never written in place, so the race
// detector must stay quiet and its size matches its capacity in the end.
func TestConcurrentScalingGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
		Name: "race", MinSize: 1, MaxSize: 4, DesiredCapacity: 1,
		InstanceConfig: driver.InstanceConfig{ImageID: "img", InstanceType: "size"},
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				// A resize that meets another one in progress may be refused.
				_ = m.SetDesiredCapacity(ctx, "race", 1+(w+i)%4)
				_ = m.PutScalingPolicy(ctx, driver.ScalingPolicy{Name: fmt.Sprintf("p%d-%d", w, i), AutoScalingGroup: "race", PolicyType: "SimpleScaling"})
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				if g, err := m.GetAutoScalingGroup(ctx, "race"); err == nil {
					_ = len(g.InstanceIDs)
				}

				_, _ = m.ListAutoScalingGroups(ctx)
			}
		}()
	}

	wg.Wait()

	g, err := m.GetAutoScalingGroup(ctx, "race")
	if err != nil {
		t.Fatalf("get group: %v", err)
	}

	if len(g.InstanceIDs) != g.DesiredCapacity {
		t.Fatalf("instances = %d, desired capacity = %d", len(g.InstanceIDs), g.DesiredCapacity)
	}
}
