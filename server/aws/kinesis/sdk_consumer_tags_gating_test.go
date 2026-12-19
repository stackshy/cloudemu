package kinesis_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awskinesis "github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func newClockedKinesisClient(t *testing.T) (*awskinesis.Client, *config.FakeClock) {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewAWS(config.WithClock(clk), config.WithAsyncSettle())

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{Kinesis: cloud.Kinesis}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return awskinesis.NewFromConfig(cfg, func(o *awskinesis.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
		o.HTTPClient = &http.Client{}
	}), clk
}

func TestSDKConsumerTaggingAndGating(t *testing.T) {
	ctx := context.Background()
	c, clk := newClockedKinesisClient(t)

	mustCreate(t, c, "s", 1)

	_, err := c.AddTagsToStream(ctx, &awskinesis.AddTagsToStreamInput{
		StreamName: aws.String("s"), Tags: map[string]string{"a": "b"},
	})

	var inUse *kinesistypes.ResourceInUseException
	if !errors.As(err, &inUse) {
		t.Fatalf("AddTagsToStream while CREATING = %v, want ResourceInUseException", err)
	}

	clk.Advance(2 * time.Second)

	sum, err := c.DescribeStreamSummary(ctx, &awskinesis.DescribeStreamSummaryInput{StreamName: aws.String("s")})
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	reg, err := c.RegisterStreamConsumer(ctx, &awskinesis.RegisterStreamConsumerInput{
		StreamARN: sum.StreamDescriptionSummary.StreamARN, ConsumerName: aws.String("efo"),
		Tags: map[string]string{"init": "1"},
	})
	if err != nil {
		t.Fatalf("RegisterStreamConsumer: %v", err)
	}

	arn := reg.Consumer.ConsumerARN

	if init, ierr := c.ListTagsForResource(ctx, &awskinesis.ListTagsForResourceInput{ResourceARN: arn}); ierr != nil ||
		len(init.Tags) != 1 || aws.ToString(init.Tags[0].Key) != "init" {
		t.Fatalf("tags at registration = %+v, %v; want init=1", init, ierr)
	}

	if _, err = c.TagResource(ctx, &awskinesis.TagResourceInput{
		ResourceARN: arn, Tags: map[string]string{"team": "x", "env": "dev"},
	}); err != nil {
		t.Fatalf("TagResource on consumer: %v", err)
	}

	if _, err = c.UntagResource(ctx, &awskinesis.UntagResourceInput{ResourceARN: arn, TagKeys: []string{"env"}}); err != nil {
		t.Fatalf("UntagResource on consumer: %v", err)
	}

	lt, err := c.ListTagsForResource(ctx, &awskinesis.ListTagsForResourceInput{ResourceARN: arn})
	if err != nil {
		t.Fatalf("ListTagsForResource on consumer: %v", err)
	}

	if len(lt.Tags) != 2 {
		t.Fatalf("consumer tags = %+v, want init and team", lt.Tags)
	}

	// Stream tags stay separate from consumer tags.
	st, err := c.ListTagsForResource(ctx, &awskinesis.ListTagsForResourceInput{ResourceARN: sum.StreamDescriptionSummary.StreamARN})
	if err != nil {
		t.Fatalf("ListTagsForResource on stream: %v", err)
	}

	if len(st.Tags) != 0 {
		t.Fatalf("stream tags = %+v, want none", st.Tags)
	}

	// A reshard leaves the stream UPDATING, which blocks tag writes.
	if _, err = c.UpdateShardCount(ctx, &awskinesis.UpdateShardCountInput{
		StreamName: aws.String("s"), TargetShardCount: aws.Int32(2), ScalingType: kinesistypes.ScalingTypeUniformScaling,
	}); err != nil {
		t.Fatalf("UpdateShardCount: %v", err)
	}

	_, err = c.TagResource(ctx, &awskinesis.TagResourceInput{ResourceARN: arn, Tags: map[string]string{"k": "v"}})
	if !errors.As(err, &inUse) {
		t.Fatalf("TagResource while UPDATING = %v, want ResourceInUseException", err)
	}

	clk.Advance(2 * time.Second)

	if _, err = c.TagResource(ctx, &awskinesis.TagResourceInput{ResourceARN: arn, Tags: map[string]string{"k": "v"}}); err != nil {
		t.Fatalf("TagResource after settle: %v", err)
	}
}

func TestSDKTagLimitExceeded(t *testing.T) {
	ctx := context.Background()
	c := newKinesisClient(t)
	mustCreate(t, c, "s", 1)

	tags := map[string]string{}
	for i := range 51 {
		tags[string(rune('a'+i/26))+string(rune('a'+i%26))] = "v"
	}

	_, err := c.AddTagsToStream(ctx, &awskinesis.AddTagsToStreamInput{StreamName: aws.String("s"), Tags: tags})

	var limit *kinesistypes.LimitExceededException
	if !errors.As(err, &limit) {
		t.Fatalf("AddTagsToStream with 51 tags = %v, want LimitExceededException", err)
	}
}

func TestSDKSubscribeToShardSecondWithinFiveSecondsRejected(t *testing.T) {
	ctx := context.Background()
	f := newLiveFixture(t, time.Minute)

	stream, shardID := f.subscribe(t, "dup", kinesistypes.ShardIteratorTypeLatest)

	sum, err := f.c.DescribeStreamSummary(ctx, &awskinesis.DescribeStreamSummaryInput{StreamName: aws.String("dup")})
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	lc, err := f.c.ListStreamConsumers(ctx, &awskinesis.ListStreamConsumersInput{StreamARN: sum.StreamDescriptionSummary.StreamARN})
	if err != nil {
		t.Fatalf("ListStreamConsumers: %v", err)
	}

	_, err = f.c.SubscribeToShard(ctx, &awskinesis.SubscribeToShardInput{
		ConsumerARN:      lc.Consumers[0].ConsumerARN,
		ShardId:          aws.String(shardID),
		StartingPosition: &kinesistypes.StartingPosition{Type: kinesistypes.ShardIteratorTypeLatest},
	})

	var inUse *kinesistypes.ResourceInUseException
	if !errors.As(err, &inUse) {
		t.Fatalf("second SubscribeToShard within 5s = %v, want ResourceInUseException", err)
	}

	_ = stream.Close()
}

// TestSDKLiveSubscriptionOutlivesCooldown proves the 5-second rule applies only
// to opening a subscription, not to the push loop that keeps one alive.
func TestSDKLiveSubscriptionOutlivesCooldown(t *testing.T) {
	if testing.Short() {
		t.Skip("waits past the 5s subscription cooldown")
	}

	f := newLiveFixture(t, time.Minute)
	stream, _ := f.subscribe(t, "outlive", kinesistypes.ShardIteratorTypeLatest)
	defer stream.Close()

	if first := nextEvent(t, stream); first == nil {
		t.Fatal("no initial event")
	}

	time.Sleep(5500 * time.Millisecond)
	putData(t, f.c, "outlive", "late")

	for range 5 {
		ev := nextEvent(t, stream)
		if ev == nil {
			t.Fatal("subscription ended after the cooldown")
		}

		if len(ev.Records) == 1 && string(ev.Records[0].Data) == "late" {
			return
		}
	}

	t.Fatal("late record never delivered after the cooldown")
}
