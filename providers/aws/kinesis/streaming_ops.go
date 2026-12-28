package kinesis

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

const (
	// subscriptionLifetime is how long one subscription stays open: Kinesis
	// pushes events "for up to 5 minutes, after which time you need to call
	// SubscribeToShard again to renew the subscription".
	subscriptionLifetime = 5 * time.Minute
	// subscriptionPoll is how often an open subscription looks for new records.
	subscriptionPoll = 200 * time.Millisecond
	// subscribeCooldown is how long a fresh SubscribeToShard for the same consumer
	// and shard is rejected after a successful one (SubscribeToShard API reference:
	// "within 5 seconds of a successful call, you'll get a ResourceInUseException").
	subscribeCooldown = 5 * time.Second
	// subscriptionHeartbeat is how long an idle subscription goes without an event
	// before it gets an empty one. Real enhanced fan-out keeps sending empty
	// SubscribeToShardEvents (roughly every 5s) that carry the continuation and
	// MillisBehindLatest, and KCL 2.x restarts a subscription that delivers nothing
	// for about 35s.
	subscriptionHeartbeat = 5 * time.Second
)

// signal is something that happens once.
type signal struct {
	once sync.Once
	ch   chan struct{}
}

func newSignal() *signal { return &signal{ch: make(chan struct{})} }

func (s *signal) send() { s.once.Do(func() { close(s.ch) }) }

// subscription is one opened SubscribeToShard. It has no goroutine: the reader
// polls the shard inside Next.
type subscription struct {
	m                    *Mock
	consumerARN, shardID string
	openedAt             time.Time
	closed               *signal // by the reader

	last *driver.SubscribeToShardResult // the last event; the reader's alone
}

var _ driver.ShardSubscription = (*subscription)(nil)

// Close ends every open subscription: the streams they read are replaced or
// shut down.
func (m *Mock) Close() error {
	m.closed.send()

	return nil
}

// Close implements driver.ShardSubscription.
func (s *subscription) Close() { s.closed.send() }

// Next implements driver.ShardSubscription. The lifetime and the heartbeat
// follow the provider clock; the poll is wall-clock time, since a fake clock's
// After fires at once.
func (s *subscription) Next(ctx context.Context) (*driver.SubscribeToShardResult, error) {
	if s.last.ContinuationSequenceNumber == "" {
		return nil, io.EOF
	}

	tick := time.NewTicker(subscriptionPoll)
	defer tick.Stop()

	for {
		if err := s.wait(ctx, tick.C); err != nil {
			return nil, err
		}

		res, err := s.m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
			ConsumerARN:            s.consumerARN,
			ShardID:                s.shardID,
			StartingPositionType:   driver.IteratorAfterSequenceNumber,
			StartingSequenceNumber: s.last.ContinuationSequenceNumber,
			Renewal:                true,
			LastEventAt:            s.last.At,
		})
		if err != nil {
			return nil, err
		}

		if !res.Idle {
			s.last = res

			return res, nil
		}
	}
}

// wait returns nil at the next tick, and an error when the subscription ended.
func (s *subscription) wait(ctx context.Context, tick <-chan time.Time) error {
	select {
	case <-ctx.Done():
		return io.EOF
	case <-s.closed.ch:
		return io.EOF
	case <-s.m.closed.ch:
		return io.EOF
	case <-tick:
	}

	switch over, err := s.takenOver(); {
	case err != nil:
		return err
	case over:
		return errInUse("a later SubscribeToShard call of consumer %s took over the subscription to shard %s", s.consumerARN, s.shardID)
	}

	if s.m.now().Sub(s.openedAt) >= subscriptionLifetime {
		return io.EOF
	}

	return nil
}

// admitSubscription enforces the 5-second rule and records that the consumer
// subscribes to the shard now.
func admitSubscription(sd *streamData, consumerARN, shardID string, now time.Time) error {
	key := subscribeKey(consumerARN, shardID)

	if last, ok := sd.lastSubscribe[key]; ok && now.Sub(last) < subscribeCooldown {
		return errInUse("consumer %s already has a subscription to shard %s opened within the last %s",
			consumerARN, shardID, subscribeCooldown)
	}

	if sd.lastSubscribe == nil {
		sd.lastSubscribe = map[string]time.Time{}
	}

	sd.lastSubscribe[key] = now

	return nil
}

// takenOver reports whether the consumer opened a later subscription to the
// shard.
func (s *subscription) takenOver() (bool, error) {
	sd, _, err := s.m.findConsumerStream("", "", s.consumerARN)
	if err != nil {
		return false, err
	}

	return !sd.lastSubscribe[subscribeKey(s.consumerARN, s.shardID)].Equal(s.openedAt), nil
}

func subscribeKey(consumerARN, shardID string) string { return consumerARN + "|" + shardID }

// stampEvent sets the read time and, on a renewal that found nothing new on an
// open shard within one heartbeat of the last pushed event, marks it idle.
func stampEvent(in *driver.SubscribeToShardInput, res *driver.SubscribeToShardResult, now time.Time) {
	res.At = now
	res.Idle = in.Renewal && len(res.Records) == 0 && res.ContinuationSequenceNumber != "" &&
		now.Sub(in.LastEventAt) < subscriptionHeartbeat
}
