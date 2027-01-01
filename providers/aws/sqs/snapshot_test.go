package sqs

import (
	"bytes"
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TestSnapshotRestoreRoundTrip proves the SQS mock serializes its entire state
// and restores it into a fresh mock identity-preservingly: re-snapshotting the
// restored mock yields byte-identical JSON, and the seeded queue plus its
// enqueued messages come back under their original URL.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	q := createStdQueue(src, "orders")
	url := q.URL

	for _, body := range []string{"m1", "m2", "m3"} {
		_, err := src.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: body})
		requireNoError(t, err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst, _ := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}

	info, err := dst.GetQueueInfo(ctx, url)
	requireNoError(t, err)
	if info == nil || info.URL != url {
		t.Fatalf("restored queue info = %v, want URL %q", info, url)
	}

	msgs, err := dst.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 10})
	requireNoError(t, err)
	if len(msgs) != 3 {
		t.Fatalf("restored queue returned %d messages, want 3", len(msgs))
	}
}

// TestSnapshotKeepsLastAccessed checks a queue nobody used since its creation
// snapshots the same time before and after a restore when the clock is not in
// UTC.
func TestSnapshotKeepsLastAccessed(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.FixedZone("IST", 19800)))
	src := New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1")))

	createStdQueue(src, "idle")

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst, _ := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst, _ := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	requireNoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("empty snapshot not stable: %s vs %s", data.State, data2.State)
	}
}

// TestSnapshotDuringSend takes snapshots while FIFO sends and receives change
// the queue. Run it with -race.
func TestSnapshotDuringSend(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	q, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "events.fifo", FIFO: true})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup

	wg.Go(func() {
		for i := range 200 {
			_, err := m.SendMessage(ctx, driver.SendMessageInput{
				QueueURL: q.URL, Body: "x", GroupID: "g" + strconv.Itoa(i), DeduplicationID: strconv.Itoa(i),
			})
			if err != nil {
				t.Error(err)
			}

			_, err = m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1})
			if err != nil {
				t.Error(err)
			}
		}
	})

	for range 50 {
		_, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
		if err != nil {
			t.Error(err)
		}
	}

	wg.Wait()
}
