package notificationhubs

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// TestConcurrentPublish publishes to one topic and edits it from several
// goroutines while others read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentPublish(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateTopic(ctx, driver.TopicConfig{Name: "race"}); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.Publish(ctx, driver.PublishInput{TopicID: "race", Message: fmt.Sprintf("m%d-%d", w, i)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if _, err := m.UpdateTopic(ctx, driver.TopicConfig{Name: "race", Tags: map[string]string{"n": fmt.Sprint(i)}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				if info, err := m.GetTopic(ctx, "race"); err == nil {
					_ = len(info.Tags)
				}
			}
		}()
	}

	wg.Wait()

	td, ok := m.topics.Get("race")
	if !ok {
		t.Fatal("topic is gone")
	}

	if got := len(td.messages); got != workers*iterations {
		t.Fatalf("messages = %d, want %d", got, workers*iterations)
	}
}
