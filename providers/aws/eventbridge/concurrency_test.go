package eventbridge

import (
	"context"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TestConcurrentBusRaceFree publishes events and toggles a rule on the default
// bus while other goroutines list its rules. A stored bus and rule are never
// written in place, so the race detector must stay quiet.
func TestConcurrentBusRaceFree(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.PutRule(ctx, &driver.RuleConfig{Name: "r", EventPattern: `{"source":["my.app"]}`}); err != nil {
		t.Fatalf("put rule: %v", err)
	}

	const workers, iterations = 8, 25

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				if _, err := m.PutEvents(ctx, []driver.Event{{Source: "my.app", DetailType: "T", Detail: "{}"}}); err != nil {
					t.Errorf("put events: %v", err)
					return
				}

				if (w+i)%2 == 0 {
					_ = m.DisableRule(ctx, "", "r")
				} else {
					_ = m.EnableRule(ctx, "", "r")
				}
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.ListRules(ctx, "")
			}
		}()
	}

	wg.Wait()

	rules, err := m.ListRules(ctx, "")
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}

	if len(rules) != 1 {
		t.Fatalf("rules = %d, want 1", len(rules))
	}
}
