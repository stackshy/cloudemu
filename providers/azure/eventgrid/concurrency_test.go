package eventgrid

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TestConcurrentPublish publishes to one bus from several goroutines while
// others read its history and edit its rules. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentPublish(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.CreateEventBus(ctx, driver.EventBusConfig{Name: "race"}); err != nil {
		t.Fatalf("create bus: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for range iterations {
				if _, err := m.PutEvents(ctx, []driver.Event{{EventBus: "race", Source: "app", DetailType: "t", Detail: "{}"}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				rule := driver.RuleConfig{Name: fmt.Sprintf("r%d", w), EventBus: "race", EventPattern: `{"source":["app"]}`}
				if _, err := m.PutRule(ctx, &rule); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetEventHistory(ctx, "race", 0)
				_, _ = m.ListRules(ctx, "race")
				_, _ = m.GetEventBus(ctx, "race")
			}
		}()
	}

	wg.Wait()

	events, err := m.GetEventHistory(ctx, "race", 0)
	if err != nil {
		t.Fatalf("history: %v", err)
	}

	if got := len(events); got != workers*iterations {
		t.Fatalf("events = %d, want %d", got, workers*iterations)
	}
}
