package sns

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// TestConcurrentTopicRaceFree publishes to and subscribes on one topic while
// other goroutines read it. A stored topic is never written in place, so the
// race detector must stay quiet and no subscription may be lost.
func TestConcurrentTopicRaceFree(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	topic, err := m.CreateTopic(ctx, driver.TopicConfig{Name: "hot"})
	if err != nil {
		t.Fatalf("create topic: %v", err)
	}

	const workers, iterations = 8, 20

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				endpoint := fmt.Sprintf("w%d-%d@example.com", w, i)
				if _, err := m.Subscribe(ctx, driver.SubscriptionConfig{TopicID: topic.Name, Protocol: "email", Endpoint: endpoint}); err != nil {
					t.Errorf("subscribe: %v", err)
					return
				}

				_, _ = m.Publish(ctx, driver.PublishInput{TopicID: topic.Name, Message: "m"})
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.GetTopic(ctx, topic.Name)
				_, _ = m.ListSubscriptions(ctx, topic.Name)
			}
		}()
	}

	wg.Wait()

	subs, err := m.ListSubscriptions(ctx, topic.Name)
	if err != nil {
		t.Fatalf("list subscriptions: %v", err)
	}

	if len(subs) != workers*iterations {
		t.Fatalf("subscriptions = %d, want %d", len(subs), workers*iterations)
	}
}
