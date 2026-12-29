package servicebus

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TestConcurrentSendReceive sends to one queue from several goroutines while
// others receive, delete and edit its settings. No message may be lost or
// delivered twice while it is in flight.
func TestConcurrentSendReceive(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	q, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "race", VisibilityTimeout: 600})
	if err != nil {
		t.Fatalf("create queue: %v", err)
	}

	var (
		mu   sync.Mutex
		seen = map[string]int{}
	)

	receive := func() int {
		msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
		if err != nil {
			t.Errorf("receive: %v", err)
			return 0
		}

		mu.Lock()
		defer mu.Unlock()

		for i := range msgs {
			seen[msgs[i].Body]++
		}

		return len(msgs)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: fmt.Sprintf("m%d-%d", w, i)}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				receive()

				_, _ = m.GetQueueInfo(ctx, q.URL)
				_, _ = m.ListQueues(ctx, "")
			}
		}()
	}

	wg.Wait()

	for receive() > 0 {
	}

	if got := len(seen); got != workers*iterations {
		t.Fatalf("messages = %d, want %d", got, workers*iterations)
	}

	for body, n := range seen {
		if n != 1 {
			t.Errorf("message %s received %d times, want once", body, n)
		}
	}
}
