package redshift

import (
	"context"
	"sync"
	"testing"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestConcurrentParameterGroupResetAndDescribe modifies and resets one
// parameter group while other goroutines read its parameters. A stored group
// is never written in place, so the race detector must stay quiet and every
// read sees a whole parameter set.
func TestConcurrentParameterGroupResetAndDescribe(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateClusterParameterGroup(ctx, "hot", "redshift-1.0", "d", nil); err != nil {
		t.Fatalf("create parameter group: %v", err)
	}

	want := len(defaultRedshiftParameters())

	const workers, iterations = 8, 20

	var wg sync.WaitGroup

	for range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for range iterations {
				_, err := m.ModifyClusterParameterGroup(ctx, "hot", []rdbdriver.Parameter{{Name: "auto_analyze", Value: "false"}})
				if err != nil {
					t.Errorf("modify: %v", err)
					return
				}

				if _, err := m.ResetClusterParameterGroup(ctx, "hot", []string{"auto_analyze"}, false); err != nil {
					t.Errorf("reset: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				params, err := m.DescribeClusterParameters(ctx, "hot")
				if err != nil {
					t.Errorf("describe: %v", err)
					return
				}

				if len(params) != want {
					t.Errorf("parameters = %d, want %d", len(params), want)
					return
				}
			}
		}()
	}

	wg.Wait()

	params, err := m.DescribeClusterParameters(ctx, "hot")
	if err != nil {
		t.Fatalf("describe: %v", err)
	}

	for _, p := range params {
		if p.Name == "auto_analyze" && p.Value != "true" {
			t.Fatalf("auto_analyze = %q after the last reset, want true", p.Value)
		}
	}
}
