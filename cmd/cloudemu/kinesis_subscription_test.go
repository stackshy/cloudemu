//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	// subscriptionEndWait is how long an open SubscribeToShard stream may stay
	// open after the state it reads is reset or the subscription is taken over.
	subscriptionEndWait = 2 * time.Second
	// subscriptionCooldown is how long a second SubscribeToShard call for the
	// same consumer and shard is refused.
	subscriptionCooldown = 5 * time.Second
)

// TestServeKinesisSubscription holds the enhanced fan-out rows: the provider
// owns the subscription.
func TestServeKinesisSubscription(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "ends-on-reset", Leg: servetest.LegAWS, Run: serveSubscriptionEndsOnReset},
		{Name: "takeover", Leg: servetest.LegAWS, Run: serveSubscriptionTakeover},
	})
}

// serveSubscriptionEndsOnReset: an open aws-sdk-go-v2 SubscribeToShard stream
// ends within 2 s of /_cloudemu/reset, since the stream it reads is gone.
func serveSubscriptionEndsOnReset(t *testing.T, inst *servetest.Instance) error {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	subscribe, err := shardSubscriber(ctx, inst)
	if err != nil {
		return err
	}

	stream, err := subscribe()
	if err != nil {
		return err
	}

	defer stream.Close()

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	return subscriptionEnds(stream, "after reset")
}

// serveSubscriptionTakeover: a second call at once answers
// ResourceInUseException; after 5 s it takes over and the first stream ends.
func serveSubscriptionTakeover(t *testing.T, inst *servetest.Instance) error {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	subscribe, err := shardSubscriber(ctx, inst)
	if err != nil {
		return err
	}

	first, err := subscribe()
	if err != nil {
		return err
	}

	defer first.Close()

	var inUse *kinesistypes.ResourceInUseException
	if _, err = subscribe(); !errors.As(err, &inUse) {
		return fmt.Errorf("%w: a second subscription at once: %v, want ResourceInUseException", errUnexpected, err)
	}

	time.Sleep(subscriptionCooldown)

	second, err := subscribe()
	if err != nil {
		return fmt.Errorf("a second subscription after %v: %w", subscriptionCooldown, err)
	}

	defer second.Close()

	if err := subscriptionEnds(first, "after the takeover"); err != nil {
		return err
	}

	if err := first.Err(); !errors.As(err, &inUse) {
		return fmt.Errorf("%w: the first stream ended with %v, want ResourceInUseException", errUnexpected, err)
	}

	return nil
}

// subscriptionEnds reads stream to its end, for at most subscriptionEndWait.
func subscriptionEnds(stream *kinesis.SubscribeToShardEventStream, when string) error {
	timeout := time.After(subscriptionEndWait)

	for {
		select {
		case _, open := <-stream.Events():
			if !open {
				return nil
			}
		case <-timeout:
			return fmt.Errorf("%w: the SubscribeToShard stream is still open %s", errUnexpected, when)
		}
	}
}

// shardSubscriber makes a stream of one shard with a consumer, and returns the
// call that subscribes the consumer to the shard.
func shardSubscriber(ctx context.Context, inst *servetest.Instance) (func() (*kinesis.SubscribeToShardEventStream, error), error) {
	c := kinesis.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""))
	name := aws.String("fan-out")

	if _, err := c.CreateStream(ctx, &kinesis.CreateStreamInput{StreamName: name, ShardCount: aws.Int32(1)}); err != nil {
		return nil, fmt.Errorf("CreateStream: %w", err)
	}

	desc, err := c.DescribeStream(ctx, &kinesis.DescribeStreamInput{StreamName: name})
	if err != nil {
		return nil, fmt.Errorf("DescribeStream: %w", err)
	}

	reg, err := c.RegisterStreamConsumer(ctx, &kinesis.RegisterStreamConsumerInput{
		StreamARN: desc.StreamDescription.StreamARN, ConsumerName: aws.String("efo"),
	})
	if err != nil {
		return nil, fmt.Errorf("RegisterStreamConsumer: %w", err)
	}

	return func() (*kinesis.SubscribeToShardEventStream, error) {
		out, err := c.SubscribeToShard(ctx, &kinesis.SubscribeToShardInput{
			ConsumerARN: reg.Consumer.ConsumerARN, ShardId: desc.StreamDescription.Shards[0].ShardId,
			StartingPosition: &kinesistypes.StartingPosition{Type: kinesistypes.ShardIteratorTypeLatest},
		})
		if err != nil {
			return nil, fmt.Errorf("SubscribeToShard: %w", err)
		}

		return out.GetStream(), nil
	}, nil
}
