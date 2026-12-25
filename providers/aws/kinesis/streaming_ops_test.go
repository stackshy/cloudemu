package kinesis_test

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

// TestHeartbeatUsesClock: a renewal that finds nothing new is idle until one
// heartbeat (5s) has passed on the provider clock since the last pushed event.
func TestHeartbeatUsesClock(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	shardID := seedShard(t, ctx, m, 0)
	consumer := subscribeFixture(t, ctx, m)

	first, err := m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shardID, StartingPositionType: driver.IteratorLatest,
	})
	if err != nil {
		t.Fatalf("SubscribeToShard: %v", err)
	}

	if !first.At.Equal(clk.Now()) || first.Idle {
		t.Fatalf("first event At=%v Idle=%v, want At=%v and not idle", first.At, first.Idle, clk.Now())
	}

	renew := func() *driver.SubscribeToShardResult {
		t.Helper()

		res, rerr := m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
			ConsumerARN: consumer, ShardID: shardID,
			StartingPositionType:   driver.IteratorAfterSequenceNumber,
			StartingSequenceNumber: first.ContinuationSequenceNumber,
			Renewal:                true,
			LastEventAt:            first.At,
		})
		if rerr != nil {
			t.Fatalf("renewal: %v", rerr)
		}

		return res
	}

	clk.Advance(4 * time.Second)

	if res := renew(); !res.Idle {
		t.Fatalf("renewal 4s after the last event: Idle=false, want true")
	}

	clk.Advance(time.Second)

	res := renew()
	if res.Idle || !res.At.Equal(clk.Now()) {
		t.Fatalf("renewal 5s after the last event: Idle=%v At=%v, want a heartbeat at %v", res.Idle, res.At, clk.Now())
	}
}
