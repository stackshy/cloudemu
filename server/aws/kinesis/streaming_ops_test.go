package kinesis_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awskinesis "github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"

	"github.com/stackshy/cloudemu/v2/config"
)

// heartbeat is the idle interval of real enhanced fan-out.
const heartbeat = 5 * time.Second

// eventWithin returns the next SubscribeToShardEvent, or nil when none arrives
// within d.
func eventWithin(
	t *testing.T, s *awskinesis.SubscribeToShardEventStream, d time.Duration,
) *kinesistypes.SubscribeToShardEvent {
	t.Helper()

	select {
	case ev, ok := <-s.Events():
		if !ok {
			t.Fatal("stream closed")
		}

		e, isEvent := ev.(*kinesistypes.SubscribeToShardEventStreamMemberSubscribeToShardEvent)
		if !isEvent {
			t.Fatalf("unexpected event %T", ev)
		}

		return &e.Value
	case <-time.After(d):
		return nil
	}
}

// TestSubscribeToShardHeartbeatFollowsClock: an idle subscription's empty
// event is due one heartbeat after the last event on the provider clock, so a
// frozen FakeClock sends none and advancing it sends one.
func TestSubscribeToShardHeartbeatFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	f := newLiveFixtureWith(t, time.Minute, fc, nil)

	stream, _ := f.subscribe(t, "clock", kinesistypes.ShardIteratorTypeLatest)
	defer stream.Close()

	first := nextEvent(t, stream)
	if first == nil {
		t.Fatal("want the initial event")
	}

	if ev := eventWithin(t, stream, 300*time.Millisecond); ev != nil {
		t.Fatalf("event %+v on a frozen clock, want none", ev)
	}

	fc.Advance(heartbeat)

	ev := eventWithin(t, stream, 2*time.Second)
	if ev == nil {
		t.Fatal("no heartbeat within 2s after advancing the clock 5s")
	}

	if len(ev.Records) != 0 || aws.ToString(ev.ContinuationSequenceNumber) != aws.ToString(first.ContinuationSequenceNumber) {
		t.Fatalf("heartbeat = %+v, want empty records with the first continuation", ev)
	}

	if ev := eventWithin(t, stream, 300*time.Millisecond); ev != nil {
		t.Fatalf("second event %+v without advancing the clock, want none", ev)
	}
}
