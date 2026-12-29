package kinesis_test

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

func openLatest(
	t *testing.T, open func(context.Context, driver.SubscribeToShardInput) (*driver.SubscribeToShardResult, error), consumer, shard string,
) driver.ShardSubscription {
	t.Helper()

	res, err := open(t.Context(), driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shard, StartingPositionType: driver.IteratorLatest,
	})
	if err != nil {
		t.Fatalf("SubscribeToShard: %v", err)
	}

	if res.Subscription == nil {
		t.Fatal("SubscribeToShard returned no subscription")
	}

	return res.Subscription
}

// nextErr reads sub until it ends and returns the error.
func nextErr(t *testing.T, sub driver.ShardSubscription) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	for {
		if _, err := sub.Next(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("the subscription is still open")
			}

			return err
		}
	}
}

func TestSubscriptionEndsOnClose(t *testing.T) {
	m, _ := newMockClock(t)
	shard := seedShard(t, t.Context(), m, 0)
	sub := openLatest(t, m.SubscribeToShard, subscribeFixture(t, t.Context(), m), shard)

	time.AfterFunc(20*time.Millisecond, func() { _ = m.Close() })

	if err := nextErr(t, sub); !errors.Is(err, io.EOF) {
		t.Fatalf("Next after Close = %v, want io.EOF", err)
	}

	if err := m.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestSubscriptionEndsWithReader(t *testing.T) {
	m, _ := newMockClock(t)
	shard := seedShard(t, t.Context(), m, 0)
	sub := openLatest(t, m.SubscribeToShard, subscribeFixture(t, t.Context(), m), shard)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := sub.Next(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("Next with a canceled context = %v, want io.EOF", err)
	}

	sub.Close()
	sub.Close()

	if err := nextErr(t, sub); !errors.Is(err, io.EOF) {
		t.Fatalf("Next after Close = %v, want io.EOF", err)
	}
}

// TestSubscriptionLifetimeUsesClock: a subscription ends after 5 minutes of the
// provider clock, and not earlier.
func TestSubscriptionLifetimeUsesClock(t *testing.T) {
	m, clk := newMockClock(t)
	shard := seedShard(t, t.Context(), m, 0)
	sub := openLatest(t, m.SubscribeToShard, subscribeFixture(t, t.Context(), m), shard)

	clk.Advance(5*time.Minute - time.Second)

	if ev, err := sub.Next(t.Context()); err != nil || len(ev.Records) != 0 {
		t.Fatalf("Next before the end = %+v, %v, want a heartbeat", ev, err)
	}

	clk.Advance(time.Second)

	if err := nextErr(t, sub); !errors.Is(err, io.EOF) {
		t.Fatalf("Next after 5 minutes = %v, want io.EOF", err)
	}
}

// TestSubscriptionTakeover: within 5 seconds a second call is refused and the
// first subscription goes on; later the second takes over and the first ends
// with ResourceInUseException.
func TestSubscriptionTakeover(t *testing.T) {
	m, clk := newMockClock(t)
	shard := seedShard(t, t.Context(), m, 0)
	consumer := subscribeFixture(t, t.Context(), m)
	first := openLatest(t, m.SubscribeToShard, consumer, shard)

	clk.Advance(4 * time.Second)

	if _, err := m.SubscribeToShard(t.Context(), driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shard, StartingPositionType: driver.IteratorLatest,
	}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("second call after 4s = %v, want ResourceInUseException", err)
	}

	if _, err := m.PutRecord(t.Context(), driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte("a")}); err != nil {
		t.Fatalf("PutRecord: %v", err)
	}

	if ev, err := first.Next(t.Context()); err != nil || len(ev.Records) != 1 {
		t.Fatalf("the first subscription after a refused call = %+v, %v, want the record", ev, err)
	}

	clk.Advance(time.Second)

	second := openLatest(t, m.SubscribeToShard, consumer, shard)

	if err := nextErr(t, first); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("the first subscription ended with %v, want ResourceInUseException", err)
	}

	clk.Advance(5 * time.Second)

	if _, err := second.Next(t.Context()); err != nil {
		t.Fatalf("the second subscription: %v", err)
	}
}

// TestSubscriptionShardEnd: the last event of a closed shard names its
// children, and the subscription ends after it.
func TestSubscriptionShardEnd(t *testing.T) {
	m, _ := newMockClock(t)
	shard := seedShard(t, t.Context(), m, 0)
	sub := openLatest(t, m.SubscribeToShard, subscribeFixture(t, t.Context(), m), shard)

	if _, _, err := m.UpdateShardCount(t.Context(), "s", "", 2, ""); err != nil {
		t.Fatalf("UpdateShardCount: %v", err)
	}

	ev, err := sub.Next(t.Context())
	if err != nil || ev.ContinuationSequenceNumber != "" || len(ev.ChildShards) != 2 {
		t.Fatalf("Next on a closed shard = %+v, %v, want 2 children and no continuation", ev, err)
	}

	if _, err = sub.Next(t.Context()); !errors.Is(err, io.EOF) {
		t.Fatalf("Next after the shard end = %v, want io.EOF", err)
	}
}

// Readers, takeovers and Close at the same time (run with -race).
func TestSubscriptionConcurrentUse(t *testing.T) {
	m, clk := newMockClock(t)
	shard := seedShard(t, t.Context(), m, 0)
	consumer := subscribeFixture(t, t.Context(), m)

	var wg sync.WaitGroup

	for range 5 {
		sub := openLatest(t, m.SubscribeToShard, consumer, shard)

		wg.Go(func() {
			for {
				if _, err := sub.Next(context.Background()); err != nil {
					return
				}
			}
		})

		clk.Advance(5 * time.Second)
	}

	wg.Go(func() { _ = m.Close() })
	wg.Wait()
}
