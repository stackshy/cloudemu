package sqs

import (
	"context"
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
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

	gap := &servetest.Gap{Issues: []string{"G2"}, Symptom: "context deadline exceeded"}

	servetest.Expect(t, gap, "long poll on the provider clock", func() error {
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
