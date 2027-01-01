package kinesis_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awskinesis "github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"

	"github.com/stackshy/cloudemu/v2/config"
)

// TestSDKSubscribeToShardEndsOnProviderClose: a reset closes the provider the
// stream reads, and the stream ends without an exception.
func TestSDKSubscribeToShardEndsOnProviderClose(t *testing.T) {
	f := newLiveFixture(t)

	stream, _ := f.subscribe(t, "reset", kinesistypes.ShardIteratorTypeLatest)
	defer stream.Close()

	if nextEvent(t, stream) == nil {
		t.Fatal("want the initial event")
	}

	if err := f.cloud.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if ev := nextEvent(t, stream); ev != nil {
		t.Fatalf("want the stream to end, got event %+v", ev)
	}

	if err := stream.Err(); err != nil && !benignStreamTeardown(err) {
		t.Fatalf("stream error: %v", err)
	}

	f.waitNoActive(t)
}

// TestSDKSubscribeToShardTakeover: a second call within 5 seconds is refused.
// A later one gets the subscription, and the first stream ends with
// ResourceInUseException.
func TestSDKSubscribeToShardTakeover(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	f := newLiveFixtureWith(t, fc, nil)

	stream, shard := f.subscribe(t, "takeover", kinesistypes.ShardIteratorTypeLatest)
	defer stream.Close()

	if nextEvent(t, stream) == nil {
		t.Fatal("want the initial event")
	}

	sum, err := f.c.DescribeStreamSummary(context.Background(), &awskinesis.DescribeStreamSummaryInput{StreamName: aws.String("takeover")})
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	consumers, err := f.c.ListStreamConsumers(context.Background(),
		&awskinesis.ListStreamConsumersInput{StreamARN: sum.StreamDescriptionSummary.StreamARN})
	if err != nil {
		t.Fatalf("ListStreamConsumers: %v", err)
	}

	again := func() (*awskinesis.SubscribeToShardOutput, error) {
		return f.c.SubscribeToShard(context.Background(), &awskinesis.SubscribeToShardInput{
			ConsumerARN: consumers.Consumers[0].ConsumerARN, ShardId: aws.String(shard),
			StartingPosition: &kinesistypes.StartingPosition{Type: kinesistypes.ShardIteratorTypeLatest},
		})
	}

	var inUse *kinesistypes.ResourceInUseException
	if _, err := again(); !errors.As(err, &inUse) {
		t.Fatalf("a second call at once = %v, want ResourceInUseException", err)
	}

	fc.Advance(heartbeat)

	out, err := again()
	if err != nil {
		t.Fatalf("a second call after 5s: %v", err)
	}

	second := out.GetStream()
	defer second.Close()

	for nextEvent(t, stream) != nil { // a heartbeat may come first
	}

	if err := stream.Err(); !errors.As(err, &inUse) {
		t.Fatalf("the first stream ended with %v, want ResourceInUseException", err)
	}

	putData(t, f.c, "takeover", "new")

	ev := nextEvent(t, second)
	for ev != nil && len(ev.Records) == 0 {
		ev = nextEvent(t, second)
	}

	if ev == nil || string(ev.Records[0].Data) != "new" {
		t.Fatalf("the second stream got %+v, want the new record", ev)
	}
}
