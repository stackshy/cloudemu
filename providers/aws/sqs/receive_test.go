package sqs

import (
	"context"
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var (
	errLongPollSlow     = stderrors.New("long poll answered late")
	errLongPollMessages = stderrors.New("long poll returned messages from an empty queue")
)

// A long poll waits on the provider clock. With a FakeClock its deadline is
// already due, so it answers at once like a short poll instead of waiting on
// the wall clock until the caller's context ends.
func TestLongPollUsesProviderClock(t *testing.T) {
	m, _ := newTestMock()
	q := createStdQueue(m, "long-poll-clock")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	servetest.Expect(t, nil, "long poll on the provider clock", func() error {
		start := time.Now()

		msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{
			QueueURL: q.URL, WaitTimeSeconds: 20, WaitTimeSecondsSet: true,
		})
		if err != nil {
			return err
		}

		if elapsed := time.Since(start); elapsed > time.Second {
			return fmt.Errorf("%w: after %s", errLongPollSlow, elapsed)
		}

		if len(msgs) != 0 {
			return fmt.Errorf("%w: %d", errLongPollMessages, len(msgs))
		}

		return nil
	})
}

// While a long poll waits, the caller's write scope is parked, so a snapshot
// never waits for it. The message that ends the wait is marked in flight
// after the scope is back.
func TestLongPollParksStateScope(t *testing.T) {
	m := New(config.NewOptions(config.WithRegion("us-east-1"), config.WithAccountID("123456789012")))
	q := createStdQueue(m, "long-poll-park")
	gate := snapshot.NewGate(config.RealClock{})

	ctx, exit := gate.EnterContext(t.Context(), "receive")
	defer exit()

	type result struct {
		msgs    []driver.Message
		err     error
		writers int
	}

	done := make(chan result, 1)

	go func() {
		msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{
			QueueURL: q.URL, WaitTimeSeconds: 20, WaitTimeSecondsSet: true,
		})
		done <- result{msgs: msgs, err: err, writers: len(gate.Writers())}
	}()

	waitParked(t, gate)

	start := time.Now()

	if _, err := m.SendMessage(t.Context(), driver.SendMessageInput{QueueURL: q.URL, Body: "wake"}); err != nil {
		t.Fatal(err)
	}

	select {
	case r := <-done:
		if r.err != nil || len(r.msgs) != 1 || r.msgs[0].Body != "wake" {
			t.Fatalf("receive = %+v, %v; want the message sent during the wait", r.msgs, r.err)
		}

		if r.writers != 1 {
			t.Fatalf("%d writers when the receive returned, want its scope back", r.writers)
		}

		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("the waiting receive returned %s after the send", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the long poll did not return the message sent during the wait")
	}
}

// waitParked waits until gate lists no running writer.
func waitParked(t *testing.T, gate *snapshot.Gate) {
	t.Helper()

	for deadline := time.Now().Add(time.Second); len(gate.Writers()) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the long poll still holds its scope: %+v", gate.Writers())
		}
	}
}
