package sqs

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// activeQueues returns the names of the queues Tick samples.
func activeQueues(m *Mock) []string {
	names := []string{}

	m.active.RangeFrom("", 0, func(url string, _ struct{}) bool {
		if qd, ok := m.queues.Get(url); ok {
			names = append(names, qd.info.Name)
		}

		return true
	})

	return names
}

func requireActive(t *testing.T, m *Mock, want ...string) {
	t.Helper()

	if got := activeQueues(m); !slices.Equal(got, want) {
		t.Fatalf("active queues %q, want %q", got, want)
	}
}

// TestActiveSetFollowsUse drops an empty queue six hours after its last
// action, so a tick no longer visits it, and takes it back with the next one.
func TestActiveSetFollowsUse(t *testing.T) {
	ctx := context.Background()
	m, rec, fc := newGaugeMock()
	idle := createStdQueue(m, "idle")
	full := createStdQueue(m, "full")
	sendN(t, m, full.URL, 1)

	fc.Advance(activeWindow - time.Second)
	m.Tick(ctx, fc.Now())
	requireActive(t, m, "full", "idle")

	fc.Advance(time.Minute)
	rec.reset()
	m.Tick(ctx, fc.Now())
	requireActive(t, m, "full")
	requireNoGauge(t, rec, metricVisible, "idle")
	requireGauge(t, rec, metricVisible, "full", 1, unitCount)

	_, err := m.GetQueueInfo(ctx, idle.URL)
	requireNoError(t, err)
	requireActive(t, m, "full", "idle")

	fc.Advance(time.Minute)
	m.Tick(ctx, fc.Now())
	requireGauge(t, rec, metricVisible, "idle", 0, unitCount)

	requireNoError(t, m.DeleteQueue(ctx, full.URL))
	requireActive(t, m, "idle")
}

// TestActiveSetTakesDeadLetters makes an idle queue active when a message
// reaches it without an action on the queue: as the dead-letter queue of
// another one, or as the destination of a move task.
func TestActiveSetTakesDeadLetters(t *testing.T) {
	ctx := context.Background()
	m, _, fc := newGaugeMock()
	dlq := createStdQueue(m, "dlq")
	target := createStdQueue(m, "target")

	fc.Advance(activeWindow)
	m.Tick(ctx, fc.Now())
	requireActive(t, m)

	src, err := m.CreateQueue(ctx, driver.QueueConfig{
		Name: "src", DeadLetterQueue: &driver.DeadLetterConfig{TargetQueueURL: dlq.URL, MaxReceiveCount: 1},
	})
	requireNoError(t, err)
	sendN(t, m, src.URL, 1)

	for range 2 {
		_, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: src.URL, VisibilityTimeout: 1})
		requireNoError(t, err)
		fc.Advance(2 * time.Second)
	}

	requireActive(t, m, "dlq", "src")

	if !m.appendMessageToQueue(target.URL, &sqsMessage{ID: "moved", Body: "b"}) {
		t.Fatal("target queue not found")
	}

	requireActive(t, m, "dlq", "src", "target")
}

// TestActiveSetRestored rebuilds the set from the saved queues: one that
// holds messages is active however old its last action is.
func TestActiveSetRestored(t *testing.T) {
	ctx := context.Background()
	src, _, fc := newGaugeMock()
	full := createStdQueue(src, "full")
	createStdQueue(src, "idle")
	sendN(t, src, full.URL, 2)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst, rec, _ := newGaugeMock()
	requireNoError(t, dst.Restore(ctx, data))

	if !dst.Tick(ctx, fc.Now().Add(2*activeWindow)) {
		t.Fatal("a restored queue holding messages published no gauges")
	}

	requireGauge(t, rec, metricVisible, "full", 2, unitCount)
	requireNoGauge(t, rec, metricVisible, "idle")
	requireActive(t, dst, "full")
}

// TestActiveSetConcurrent sends, creates and deletes while ticks drop idle
// queues: no queue that holds a message is ever left out.
func TestActiveSetConcurrent(t *testing.T) {
	const workers, rounds = 4, 200

	ctx := context.Background()
	m, _, fc := newGaugeMock()

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				name := fmt.Sprintf("q-%d-%d", w, i%5)
				q := createStdQueue(m, name)

				if i%3 == 0 {
					_ = m.DeleteQueue(ctx, q.URL)
					q = createStdQueue(m, name)
				}

				if _, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "b"}); err != nil {
					t.Errorf("SendMessage: %v", err)
				}

				if i%2 == 0 {
					_ = m.PurgeQueue(ctx, q.URL)
				}
			}
		}()
	}

	done := make(chan struct{})

	go func() {
		defer close(done)

		// Far enough ahead that every empty queue is idle.
		for range rounds {
			m.Tick(ctx, fc.Now().Add(2*activeWindow))
		}
	}()

	wg.Wait()
	<-done

	for url, qd := range m.queues.All() {
		if len(qd.rt.Load().messages) > 0 && !m.active.Has(url) {
			t.Errorf("queue %s holds messages and is not active", qd.info.Name)
		}
	}
}
