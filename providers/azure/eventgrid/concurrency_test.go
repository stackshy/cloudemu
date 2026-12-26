package eventgrid

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

// TestConcurrentGridResources writes, reads, moves, purges and snapshots the
// Event Grid resources from several goroutines. When all is deleted, no
// delivery rule is left behind.
func TestConcurrentGridResources(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	t.Cleanup(func() { _ = m.Close() })

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Go(func() {
			name := fmt.Sprintf("r%d", w%2) // two workers share each name

			for range iterations {
				_, _ = m.CreateOrUpdateDomain(ctx, ref(name), driver.EventGridDomainInput{Tags: map[string]string{"w": name}})
				_ = m.PutDomainTopic(ctx, ref(name), "t")
				_, _ = m.RegenerateDomainKey(ctx, ref(name), "key1")
				_, _ = m.CreateOrUpdateSystemTopic(ctx, ref(name), driver.EventGridSystemTopicInput{Source: accountID})
				_ = m.PutSystemTopicSubscription(ctx, ref(name), hook(name))
				_, _ = m.PutScopedSubscription(ctx, groupID, hook(name))
				_, _ = m.PutScopedSubscription(ctx, accountID, hook(name))
				_ = m.PublishResourceEvents(ctx, accountOperation("write"))
				_ = m.MoveScopedSubscriptions(ctx, scope.Move{ResourceID: accountID, OldRoot: groupID, NewRoot: subID + "/resourceGroups/rg2"})
				_, _ = m.DeleteSystemTopic(ctx, ref(name))
				_ = m.DeleteScopedSubscriptionsUnder(ctx, accountID)
			}
		})
		wg.Go(func() {
			for range iterations {
				_, _ = m.ListDomains(ctx, "s1", "")
				_, _ = m.ListDomainTopics(ctx, ref("r0"))
				_, _ = m.ListSystemTopics(ctx, "s1", "")
				_, _ = m.ListSystemTopicSubscriptions(ctx, ref("r0"))
				_, _ = m.ListScopedSubscriptions(ctx, groupID)

				if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
					t.Errorf("snapshot: %v", err)
				}
			}
		})
	}

	wg.Wait()

	for _, rg := range []string{"rg1", "rg2"} {
		if err := m.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: rg}); err != nil {
			t.Fatalf("purge: %v", err)
		}
	}

	for name, bd := range m.systemBuses.All() {
		if n := bd.rules.Len(); n != 0 {
			t.Errorf("delivery bus %s keeps %d rules of deleted event subscriptions", name, n)
		}
	}
}
