package servicebus

import (
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	q, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "q", Tags: map[string]string{"env": "before"}})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "first"}); err != nil {
		t.Fatal(err)
	}

	err = snapshottest.Isolated(ctx, m, func() error {
		if _, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "second"}); err != nil {
			return err
		}

		msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1, VisibilityTimeout: 30})
		if err != nil || len(msgs) == 0 {
			return fmt.Errorf("received %d messages: %w", len(msgs), err)
		}

		return m.DeleteMessage(ctx, q.URL, msgs[0].ReceiptHandle)
	})
	if err != nil {
		t.Fatal(err)
	}
}
