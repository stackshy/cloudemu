package kinesis_test

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/kinesis"
	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

func newMock(t *testing.T) *kinesis.Mock {
	t.Helper()

	return kinesis.New(config.NewOptions())
}

func TestSequenceNumbersAreMonotonic(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	var prev string

	for i := 0; i < 5; i++ {
		res, err := m.PutRecord(ctx, driver.PutRecordInput{
			StreamName: "s", PartitionKey: "k", Data: []byte("d"),
		})
		if err != nil {
			t.Fatalf("PutRecord: %v", err)
		}

		if prev != "" && res.SequenceNumber <= prev {
			t.Fatalf("sequence not increasing: %s then %s", prev, res.SequenceNumber)
		}

		prev = res.SequenceNumber
	}
}

func TestPartitionKeyRoutingIsDeterministic(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 4}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	first, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "same-key", Data: []byte("1")})
	if err != nil {
		t.Fatalf("PutRecord: %v", err)
	}

	second, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "same-key", Data: []byte("2")})
	if err != nil {
		t.Fatalf("PutRecord: %v", err)
	}

	if first.ShardID != second.ShardID {
		t.Fatalf("same partition key routed to different shards: %s vs %s", first.ShardID, second.ShardID)
	}
}

func TestGetRecordsAdvancesIterator(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	for i := 0; i < 3; i++ {
		if _, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte{byte(i)}}); err != nil {
			t.Fatalf("PutRecord: %v", err)
		}
	}

	desc, err := m.DescribeStream(ctx, "s", "", 0, "")
	if err != nil {
		t.Fatalf("DescribeStream: %v", err)
	}

	shardID := desc.Shards[0].ShardID

	it, err := m.GetShardIterator(ctx, driver.GetShardIteratorInput{
		StreamName: "s", ShardID: shardID, ShardIteratorType: driver.IteratorTrimHorizon,
	})
	if err != nil {
		t.Fatalf("GetShardIterator: %v", err)
	}

	out, err := m.GetRecords(ctx, it, 2)
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}

	if len(out.Records) != 2 {
		t.Fatalf("want 2 records, got %d", len(out.Records))
	}

	out2, err := m.GetRecords(ctx, out.NextShardIterator, 10)
	if err != nil {
		t.Fatalf("GetRecords(2): %v", err)
	}

	if len(out2.Records) != 1 {
		t.Fatalf("want 1 remaining record, got %d", len(out2.Records))
	}
}

// TestGetRecordsReportsMillisBehindLatest verifies MillisBehindLatest reflects
// the gap between the tip of the shard and the last record a GetRecords call
// returned, matching real Kinesis: 0 once caught up, positive while records
// remain unread.
func TestGetRecordsReportsMillisBehindLatest(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	for i := 0; i < 3; i++ {
		if _, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte{byte(i)}}); err != nil {
			t.Fatalf("PutRecord %d: %v", i, err)
		}

		clk.Advance(time.Second)
	}

	desc, err := m.DescribeStream(ctx, "s", "", 0, "")
	if err != nil {
		t.Fatalf("DescribeStream: %v", err)
	}

	it := trimHorizonIterator(t, ctx, m, desc.Shards[0].ShardID)

	// Reading only the first of 3 records (spaced 1s apart) leaves 2s behind the
	// tip of the shard.
	out, err := m.GetRecords(ctx, it, 1)
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}

	if want := (2 * time.Second).Milliseconds(); out.MillisBehindLatest != want {
		t.Fatalf("MillisBehindLatest = %d, want %d", out.MillisBehindLatest, want)
	}

	// Draining the rest catches the iterator up to the tip: 0.
	out2, err := m.GetRecords(ctx, out.NextShardIterator, 10)
	if err != nil {
		t.Fatalf("GetRecords(2): %v", err)
	}

	if out2.MillisBehindLatest != 0 {
		t.Fatalf("MillisBehindLatest after catching up = %d, want 0", out2.MillisBehindLatest)
	}
}

func TestRetentionGuards(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	// Default is 24h; decreasing below current fails, increasing works.
	if err := m.IncreaseStreamRetentionPeriod(ctx, "s", "", 48); err != nil {
		t.Fatalf("IncreaseStreamRetentionPeriod: %v", err)
	}

	if err := m.IncreaseStreamRetentionPeriod(ctx, "s", "", 24); err == nil {
		t.Fatal("increasing to a lower value should fail")
	}
}

func TestPutRecordRejectsOversizeData(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	_, err := m.PutRecord(ctx, driver.PutRecordInput{
		StreamName:   "s",
		PartitionKey: "k",
		Data:         make([]byte, (1<<20)+1),
	})

	apiErr, ok := err.(*cerrors.Error)
	if !ok || apiErr.Reason != driver.ExInvalidArgument {
		t.Fatalf("oversize record should be InvalidArgumentException, got %v", err)
	}
}

func TestPutRecordsRejectsTooManyRecords(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	entries := make([]driver.PutRecordsRequestEntry, 501)
	for i := range entries {
		entries[i] = driver.PutRecordsRequestEntry{PartitionKey: "k", Data: []byte("x")}
	}

	_, _, err := m.PutRecords(ctx, "s", "", entries)

	apiErr, ok := err.(*cerrors.Error)
	if !ok || apiErr.Reason != driver.ExInvalidArgument {
		t.Fatalf("501-record batch should be InvalidArgumentException, got %v", err)
	}
}

// newMockClock builds a Kinesis mock driven by a FakeClock so iterator expiry is
// deterministic.
func newMockClock(t *testing.T) (*kinesis.Mock, *config.FakeClock) {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

	return kinesis.New(config.NewOptions(config.WithClock(clk))), clk
}

// seedShard creates a single-shard stream, writes n records, and returns the
// shard id.
func seedShard(t *testing.T, ctx context.Context, m *kinesis.Mock, n int) string {
	t.Helper()

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	for i := 0; i < n; i++ {
		if _, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte{byte(i)}}); err != nil {
			t.Fatalf("PutRecord: %v", err)
		}
	}

	desc, err := m.DescribeStream(ctx, "s", "", 0, "")
	if err != nil {
		t.Fatalf("DescribeStream: %v", err)
	}

	return desc.Shards[0].ShardID
}

func trimHorizonIterator(t *testing.T, ctx context.Context, m *kinesis.Mock, shardID string) string {
	t.Helper()

	it, err := m.GetShardIterator(ctx, driver.GetShardIteratorInput{
		StreamName: "s", ShardID: shardID, ShardIteratorType: driver.IteratorTrimHorizon,
	})
	if err != nil {
		t.Fatalf("GetShardIterator: %v", err)
	}

	return it
}

func TestShardIteratorValidWithinTTL(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	shardID := seedShard(t, ctx, m, 3)
	it := trimHorizonIterator(t, ctx, m, shardID)

	// Just under the 5-minute window: the iterator still works.
	clk.Advance(5*time.Minute - time.Second)

	out, err := m.GetRecords(ctx, it, 10)
	if err != nil {
		t.Fatalf("GetRecords within TTL: %v", err)
	}

	if len(out.Records) != 3 {
		t.Fatalf("want 3 records, got %d", len(out.Records))
	}
}

func TestShardIteratorExpiresAfterTTL(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	shardID := seedShard(t, ctx, m, 1)
	it := trimHorizonIterator(t, ctx, m, shardID)

	// Past the 5-minute window: GetRecords must reject the iterator.
	clk.Advance(5*time.Minute + time.Second)

	_, err := m.GetRecords(ctx, it, 10)

	apiErr, ok := err.(*cerrors.Error)
	if !ok || apiErr.Reason != driver.ExExpiredIterator {
		t.Fatalf("expired iterator should be ExpiredIteratorException, got %v", err)
	}
}

func TestGetRecordsRefreshesNextShardIterator(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	shardID := seedShard(t, ctx, m, 1)
	it := trimHorizonIterator(t, ctx, m, shardID)

	// A client polling in a loop: each GetRecords advances the clock by nearly
	// the full window, but the refreshed NextShardIterator keeps it alive.
	for i := 0; i < 5; i++ {
		out, err := m.GetRecords(ctx, it, 10)
		if err != nil {
			t.Fatalf("GetRecords poll %d: %v", i, err)
		}

		clk.Advance(5*time.Minute - time.Second)
		it = out.NextShardIterator
	}
}

func TestExpiredIteratorForMissingShard(t *testing.T) {
	ctx := context.Background()
	m, _ := newMockClock(t)

	seedShard(t, ctx, m, 1)

	// Split the single shard so a higher-indexed child shard (shardId-...002)
	// exists, and grab an iterator positioned on it.
	if err := m.SplitShard(ctx, "s", "", "shardId-000000000000",
		"170141183460469231731687303715884105728"); err != nil {
		t.Fatalf("SplitShard: %v", err)
	}

	it := trimHorizonIterator(t, ctx, m, "shardId-000000000002")

	// Recreate the stream with a single shard so the token's stream lookup
	// succeeds but its shard id no longer exists: the missing-shard
	// ExpiredIterator path must still fire.
	if err := m.DeleteStream(ctx, "s", "", true); err != nil {
		t.Fatalf("DeleteStream: %v", err)
	}

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	_, err := m.GetRecords(ctx, it, 10)

	apiErr, ok := err.(*cerrors.Error)
	if !ok || apiErr.Reason != driver.ExExpiredIterator {
		t.Fatalf("missing shard should be ExpiredIteratorException, got %v", err)
	}
}

// TestConsumerARNCarriesCreationTimestamp verifies the enhanced-fan-out consumer
// ARN ends with the creation timestamp (Unix seconds) as real Kinesis does, the
// documented Consumer.ConsumerARN pattern requires a trailing ":[0-9]+", and
// that recreating a consumer with the same name at a later time yields a distinct
// ARN.
func TestConsumerARNCarriesCreationTimestamp(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	sum, err := m.DescribeStreamSummary(ctx, "s", "")
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	arnPattern := regexp.MustCompile(`^arn:aws:kinesis:.*:\d{12}:stream/s/consumer/c:[0-9]+$`)

	c1, err := m.RegisterStreamConsumer(ctx, sum.StreamARN, "c", nil)
	if err != nil {
		t.Fatalf("RegisterStreamConsumer: %v", err)
	}

	if !arnPattern.MatchString(c1.ConsumerARN) {
		t.Fatalf("ConsumerARN %q does not match the AWS pattern", c1.ConsumerARN)
	}

	wantSuffix := ":" + strconv.FormatInt(c1.ConsumerCreationTimestamp.Unix(), 10)
	if !strings.HasSuffix(c1.ConsumerARN, wantSuffix) {
		t.Fatalf("ConsumerARN %q should end with the creation timestamp %q", c1.ConsumerARN, wantSuffix)
	}

	// Deregister, advance the clock, and recreate the same-named consumer: the
	// timestamp suffix must make the new ARN distinct.
	if err := m.DeregisterStreamConsumer(ctx, sum.StreamARN, "c", ""); err != nil {
		t.Fatalf("DeregisterStreamConsumer: %v", err)
	}

	clk.Advance(time.Minute)

	c2, err := m.RegisterStreamConsumer(ctx, sum.StreamARN, "c", nil)
	if err != nil {
		t.Fatalf("re-RegisterStreamConsumer: %v", err)
	}

	if c2.ConsumerARN == c1.ConsumerARN {
		t.Fatalf("recreated consumer reused the ARN %q; real Kinesis mints a new one", c2.ConsumerARN)
	}
}

// TestConsumerARNUniqueSameSecond drives register/deregister/re-register cycles
// for one consumer name under the REAL wall-clock, the realistic case a fake
// clock advanced a full minute never exercises. Because cloudemu registers
// instantly, many cycles land in the same wall-clock second; every ARN must still
// be distinct (and each a valid AWS consumer ARN), so IAM/terraform/e2e loops that
// key off the ARN never see a stale reuse.
func TestConsumerARNUniqueSameSecond(t *testing.T) {
	ctx := context.Background()
	m := newMock(t) // real clock: same-second cycles are the whole point

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	sum, err := m.DescribeStreamSummary(ctx, "s", "")
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	arnPattern := regexp.MustCompile(`^arn:aws:kinesis:.*:\d{12}:stream/s/consumer/c:[0-9]+$`)
	seen := make(map[string]struct{})

	const cycles = 50

	var prevSuffix int64

	for i := 0; i < cycles; i++ {
		c, regErr := m.RegisterStreamConsumer(ctx, sum.StreamARN, "c", nil)
		if regErr != nil {
			t.Fatalf("RegisterStreamConsumer (cycle %d): %v", i, regErr)
		}

		if !arnPattern.MatchString(c.ConsumerARN) {
			t.Fatalf("cycle %d: ConsumerARN %q does not match the AWS pattern", i, c.ConsumerARN)
		}

		if _, dup := seen[c.ConsumerARN]; dup {
			t.Fatalf("cycle %d: duplicate ConsumerARN %q across same-second re-registrations", i, c.ConsumerARN)
		}

		seen[c.ConsumerARN] = struct{}{}

		// The suffix (and thus ConsumerCreationTimestamp) must be strictly
		// increasing so a delete+re-register always yields a greater ARN.
		suffix := c.ConsumerCreationTimestamp.Unix()
		if i > 0 && suffix <= prevSuffix {
			t.Fatalf("cycle %d: suffix %d not strictly greater than previous %d", i, suffix, prevSuffix)
		}

		prevSuffix = suffix

		if !strings.HasSuffix(c.ConsumerARN, ":"+strconv.FormatInt(suffix, 10)) {
			t.Fatalf("cycle %d: ARN %q suffix disagrees with ConsumerCreationTimestamp %d", i, c.ConsumerARN, suffix)
		}

		if derErr := m.DeregisterStreamConsumer(ctx, sum.StreamARN, "c", ""); derErr != nil {
			t.Fatalf("DeregisterStreamConsumer (cycle %d): %v", i, derErr)
		}
	}

	if len(seen) != cycles {
		t.Fatalf("expected %d distinct ARNs, got %d", cycles, len(seen))
	}
}
