package kinesis_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/kinesis"
	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

func wantException(t *testing.T, err error, exception string) {
	t.Helper()

	var apiErr *driver.APIError
	if !errors.As(err, &apiErr) || apiErr.Exception != exception {
		t.Fatalf("err = %v, want %s", err, exception)
	}
}

func TestPutRecordRejectsPartitionKeyOver256Chars(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	// 256 characters is the documented maximum and is accepted, counting
	// Unicode characters (each "é" is 2 bytes) rather than bytes.
	for _, ok := range []string{strings.Repeat("k", 256), strings.Repeat("é", 256)} {
		if _, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: ok, Data: []byte("d")}); err != nil {
			t.Fatalf("PutRecord with %d-char key: %v", len([]rune(ok)), err)
		}
	}

	_, err := m.PutRecord(ctx, driver.PutRecordInput{
		StreamName: "s", PartitionKey: strings.Repeat("k", 257), Data: []byte("d"),
	})
	wantException(t, err, driver.ExValidation)

	if !strings.Contains(err.Error(), "at 'partitionKey' failed to satisfy constraint: "+
		"Member must have length less than or equal to 256") {
		t.Fatalf("message = %q", err.Error())
	}
}

func TestPutRecordsRejectsPartitionKeyOver256Chars(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	shardID := seedShard(t, ctx, m, 0)

	_, _, err := m.PutRecords(ctx, "s", "", []driver.PutRecordsRequestEntry{
		{PartitionKey: "ok", Data: []byte("a")},
		{PartitionKey: strings.Repeat("k", 257), Data: []byte("b")},
	})
	wantException(t, err, driver.ExValidation)

	if !strings.Contains(err.Error(), "at 'records.2.member.partitionKey'") {
		t.Fatalf("message = %q, want the offending entry's member path", err.Error())
	}

	// The whole request is rejected: not even the valid entry is written.
	out, err := m.GetRecords(ctx, trimHorizonIterator(t, ctx, m, shardID), 0)
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}

	if len(out.Records) != 0 {
		t.Fatalf("records written = %d, want 0", len(out.Records))
	}
}

func TestGetRecordsRejectsOutOfRangeLimit(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	shardID := seedShard(t, ctx, m, 3)
	it := trimHorizonIterator(t, ctx, m, shardID)

	for _, bad := range []int32{-1, 10001} {
		_, err := m.GetRecords(ctx, it, bad)
		wantException(t, err, driver.ExInvalidArgument)
	}

	// The bounds themselves are valid; 0 is the Go zero value for "omitted".
	for _, ok := range []int32{0, 1, 10000} {
		if _, err := m.GetRecords(ctx, it, ok); err != nil {
			t.Fatalf("GetRecords(limit=%d): %v", ok, err)
		}
	}
}

func newSettleMock(t *testing.T) (*kinesis.Mock, *config.FakeClock) {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

	return kinesis.New(config.NewOptions(config.WithClock(clk), config.WithAsyncSettle())), clk
}

func streamStatus(t *testing.T, m *kinesis.Mock, name string) string {
	t.Helper()

	sum, err := m.DescribeStreamSummary(context.Background(), name, "")
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	desc, err := m.DescribeStream(context.Background(), name, "", 0, "")
	if err != nil {
		t.Fatalf("DescribeStream: %v", err)
	}

	if desc.StreamStatus != sum.StreamStatus {
		t.Fatalf("DescribeStream status %s != DescribeStreamSummary status %s", desc.StreamStatus, sum.StreamStatus)
	}

	return sum.StreamStatus
}

func TestCreateStreamReportsCreatingUnderAsyncSettle(t *testing.T) {
	ctx := context.Background()
	m, clk := newSettleMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	if got := streamStatus(t, m, "s"); got != driver.StatusCreating {
		t.Fatalf("status right after create = %s, want CREATING", got)
	}

	list, err := m.ListStreams(ctx, "", "", 0)
	if err != nil || len(list.StreamSummaries) != 1 || list.StreamSummaries[0].StreamStatus != driver.StatusCreating {
		t.Fatalf("ListStreams = %+v, %v; want one CREATING summary", list, err)
	}

	// Only an ACTIVE stream can be deleted.
	err = m.DeleteStream(ctx, "s", "", false)
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("DeleteStream while CREATING = %v, want ResourceInUse", err)
	}

	clk.Advance(2 * time.Second)

	if got := streamStatus(t, m, "s"); got != driver.StatusActive {
		t.Fatalf("status after settle = %s, want ACTIVE", got)
	}
}

func TestDeleteStreamReportsDeletingUnderAsyncSettle(t *testing.T) {
	ctx := context.Background()
	m, clk := newSettleMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	clk.Advance(2 * time.Second)

	if err := m.DeleteStream(ctx, "s", "", false); err != nil {
		t.Fatalf("DeleteStream: %v", err)
	}

	if got := streamStatus(t, m, "s"); got != driver.StatusDeleting {
		t.Fatalf("status right after delete = %s, want DELETING", got)
	}

	// Kinesis may keep serving data operations on a DELETING stream.
	if _, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte("d")}); err != nil {
		t.Fatalf("PutRecord while DELETING: %v", err)
	}

	if err := m.DeleteStream(ctx, "s", "", false); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("second DeleteStream = %v, want ResourceInUse", err)
	}

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("re-create while DELETING = %v, want ResourceInUse", err)
	}

	// A snapshot taken mid-deletion must not resurrect the stream.
	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if strings.Contains(string(raw.State), `"StreamName":"s"`) {
		t.Fatalf("snapshot still carries the DELETING stream: %s", raw.State)
	}

	clk.Advance(2 * time.Second)

	if _, err := m.DescribeStreamSummary(ctx, "s", ""); !cerrors.IsNotFound(err) {
		t.Fatalf("DescribeStreamSummary after delete settles = %v, want ResourceNotFound", err)
	}

	list, err := m.ListStreams(ctx, "", "", 0)
	if err != nil || len(list.StreamNames) != 0 {
		t.Fatalf("ListStreams after delete = %+v, %v; want empty", list, err)
	}

	// The name is free again once deletion has completed.
	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("re-create after delete: %v", err)
	}
}

func TestStreamLifecycleImmediateWithoutAsyncSettle(t *testing.T) {
	ctx := context.Background()
	m, _ := newMockClock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	if got := streamStatus(t, m, "s"); got != driver.StatusActive {
		t.Fatalf("status = %s, want ACTIVE immediately (AsyncSettle off)", got)
	}

	if err := m.DeleteStream(ctx, "s", "", false); err != nil {
		t.Fatalf("DeleteStream: %v", err)
	}

	if _, err := m.DescribeStreamSummary(ctx, "s", ""); !cerrors.IsNotFound(err) {
		t.Fatalf("DescribeStreamSummary after delete = %v, want ResourceNotFound immediately", err)
	}
}

// subscribeFixture registers a consumer on stream "s" and returns its ARN.
func subscribeFixture(t *testing.T, ctx context.Context, m *kinesis.Mock) string {
	t.Helper()

	sum, err := m.DescribeStreamSummary(ctx, "s", "")
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	c, err := m.RegisterStreamConsumer(ctx, sum.StreamARN, "efo", nil)
	if err != nil {
		t.Fatalf("RegisterStreamConsumer: %v", err)
	}

	return c.ConsumerARN
}

// TestSubscribeToShardContinuationResumesWithoutReplay: the continuation of an
// event that delivered nothing must still capture the read position, so a
// LATEST subscription resumed with AFTER_SEQUENCE_NUMBER sees only new records.
func TestSubscribeToShardContinuationResumesWithoutReplay(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	shardID := seedShard(t, ctx, m, 2)
	consumer := subscribeFixture(t, ctx, m)

	first, err := m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shardID, StartingPositionType: driver.IteratorLatest,
	})
	if err != nil {
		t.Fatalf("SubscribeToShard LATEST: %v", err)
	}

	if len(first.Records) != 0 || first.ContinuationSequenceNumber == "" {
		t.Fatalf("LATEST event = %+v, want no records and a continuation", first)
	}

	if _, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte("new")}); err != nil {
		t.Fatalf("PutRecord: %v", err)
	}

	clk.Advance(5 * time.Second)

	next, err := m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shardID,
		StartingPositionType:   driver.IteratorAfterSequenceNumber,
		StartingSequenceNumber: first.ContinuationSequenceNumber,
	})
	if err != nil {
		t.Fatalf("SubscribeToShard AFTER continuation: %v", err)
	}

	if len(next.Records) != 1 || string(next.Records[0].Data) != "new" {
		t.Fatalf("resumed records = %+v, want only the new record", next.Records)
	}
}

// TestSubscribeToShardContinuationOnEmptyShard: on a shard with no records the
// continuation is the shard's starting sequence number, which must be accepted
// as AFTER_SEQUENCE_NUMBER (it precedes every record).
func TestSubscribeToShardContinuationOnEmptyShard(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	shardID := seedShard(t, ctx, m, 0)
	consumer := subscribeFixture(t, ctx, m)

	first, err := m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shardID, StartingPositionType: driver.IteratorTrimHorizon,
	})
	if err != nil {
		t.Fatalf("SubscribeToShard: %v", err)
	}

	if _, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte("x")}); err != nil {
		t.Fatalf("PutRecord: %v", err)
	}

	clk.Advance(5 * time.Second)

	next, err := m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shardID,
		StartingPositionType:   driver.IteratorAfterSequenceNumber,
		StartingSequenceNumber: first.ContinuationSequenceNumber,
	})
	if err != nil {
		t.Fatalf("SubscribeToShard AFTER shard start: %v", err)
	}

	if len(next.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(next.Records))
	}
}

// TestSubscribeToShardSignalsShardEnd: reading a closed shard to its end
// returns ChildShards and no continuation, the shard-end signal.
func TestSubscribeToShardSignalsShardEnd(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	shardID := seedShard(t, ctx, m, 1)
	consumer := subscribeFixture(t, ctx, m)

	if _, _, err := m.UpdateShardCount(ctx, "s", "", 2, "UNIFORM_SCALING"); err != nil {
		t.Fatalf("UpdateShardCount: %v", err)
	}

	res, err := m.SubscribeToShard(ctx, driver.SubscribeToShardInput{
		ConsumerARN: consumer, ShardID: shardID, StartingPositionType: driver.IteratorTrimHorizon,
	})
	if err != nil {
		t.Fatalf("SubscribeToShard: %v", err)
	}

	if len(res.Records) != 1 || res.ContinuationSequenceNumber != "" || len(res.ChildShards) != 2 {
		t.Fatalf("closed-shard event = %+v, want 1 record, empty continuation, 2 child shards", res)
	}
}

// TestRecreateDuringConcurrentReapKeepsNewStream races readers that reap an
// expired DELETING stream against a CreateStream that reaps the same entry and
// installs a new stream under the name. The reader's purge must never remove
// the new stream (or its ARN index entry) once CreateStream has returned nil.
func TestRecreateDuringConcurrentReapKeepsNewStream(t *testing.T) {
	ctx := context.Background()
	m, clk := newSettleMock(t)

	const (
		rounds  = 10000
		readers = 4
	)

	for round := range rounds {
		if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
			t.Fatalf("round %d: CreateStream: %v", round, err)
		}

		clk.Advance(3 * time.Second)

		if err := m.DeleteStream(ctx, "s", "", false); err != nil {
			t.Fatalf("round %d: DeleteStream: %v", round, err)
		}

		// The deletion has settled but nothing has purged the entry yet.
		clk.Advance(3 * time.Second)

		var (
			wg        sync.WaitGroup
			createErr error
			start     = make(chan struct{})
		)

		for range readers {
			wg.Go(func() {
				<-start

				_, _ = m.DescribeStreamSummary(ctx, "s", "")
			})
		}

		wg.Go(func() {
			<-start

			createErr = m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1})
		})

		close(start)
		wg.Wait()

		if createErr != nil {
			t.Fatalf("round %d: re-create: %v", round, createErr)
		}

		sum, err := m.DescribeStreamSummary(ctx, "s", "")
		if err != nil {
			t.Fatalf("round %d: re-created stream lost by name: %v", round, err)
		}

		if _, err := m.DescribeStreamSummary(ctx, "", sum.StreamARN); err != nil {
			t.Fatalf("round %d: re-created stream lost by ARN: %v", round, err)
		}

		// Let the re-created stream settle to ACTIVE, then clear it for the next round.
		clk.Advance(3 * time.Second)

		if err := m.DeleteStream(ctx, "s", "", false); err != nil {
			t.Fatalf("round %d: cleanup DeleteStream: %v", round, err)
		}

		clk.Advance(3 * time.Second)

		if _, err := m.DescribeStreamSummary(ctx, "s", ""); !cerrors.IsNotFound(err) {
			t.Fatalf("round %d: cleanup: stream still present: %v", round, err)
		}
	}
}

// TestControlPlaneOpsRequireActiveUnderAsyncSettle checks that the stream-level
// control-plane operations whose API reference lists ResourceInUseException
// ("the resource must be in the ACTIVE state") reject a CREATING or DELETING
// stream, and succeed once it is ACTIVE.
func TestControlPlaneOpsRequireActiveUnderAsyncSettle(t *testing.T) {
	ctx := context.Background()

	ops := map[string]func(m *kinesis.Mock, arn string) error{
		"UpdateShardCount": func(m *kinesis.Mock, _ string) error {
			_, _, err := m.UpdateShardCount(ctx, "s", "", 2, "UNIFORM_SCALING")
			return err
		},
		"IncreaseStreamRetentionPeriod": func(m *kinesis.Mock, _ string) error {
			return m.IncreaseStreamRetentionPeriod(ctx, "s", "", 48)
		},
		"DecreaseStreamRetentionPeriod": func(m *kinesis.Mock, _ string) error {
			return m.DecreaseStreamRetentionPeriod(ctx, "s", "", 24)
		},
		"UpdateStreamMode": func(m *kinesis.Mock, arn string) error {
			return m.UpdateStreamMode(ctx, arn, driver.ModeProvisioned)
		},
		"StartStreamEncryption": func(m *kinesis.Mock, _ string) error {
			return m.StartStreamEncryption(ctx, "s", "", driver.EncryptionKMS, "alias/aws/kinesis")
		},
		"StopStreamEncryption": func(m *kinesis.Mock, _ string) error {
			return m.StopStreamEncryption(ctx, "s", "", driver.EncryptionKMS, "alias/aws/kinesis")
		},
		"SplitShard": func(m *kinesis.Mock, _ string) error {
			return m.SplitShard(ctx, "s", "", "shardId-000000000000", "1000")
		},
		"MergeShards": func(m *kinesis.Mock, _ string) error {
			return m.MergeShards(ctx, "s", "", "shardId-000000000000", "shardId-000000000001")
		},
	}

	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			m, clk := newSettleMock(t)

			if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 2}); err != nil {
				t.Fatalf("CreateStream: %v", err)
			}

			sum, err := m.DescribeStreamSummary(ctx, "s", "")
			if err != nil {
				t.Fatalf("DescribeStreamSummary: %v", err)
			}

			if err := op(m, sum.StreamARN); !cerrors.IsFailedPrecondition(err) {
				t.Fatalf("%s while CREATING = %v, want ResourceInUse", name, err)
			}

			clk.Advance(2 * time.Second)

			if err := op(m, sum.StreamARN); err != nil {
				t.Fatalf("%s while ACTIVE: %v", name, err)
			}

			// Reshard and encryption ops leave the stream UPDATING; let it settle.
			clk.Advance(2 * time.Second)

			if err := m.DeleteStream(ctx, "s", "", false); err != nil {
				t.Fatalf("DeleteStream: %v", err)
			}

			if err := op(m, sum.StreamARN); !cerrors.IsFailedPrecondition(err) {
				t.Fatalf("%s while DELETING = %v, want ResourceInUse", name, err)
			}
		})
	}
}

// TestSnapshotOmitsArnIndexOfDeletingStream checks that a stream left out of a
// snapshot because it is DELETING takes its ARN index entry with it, while a
// live stream's entry still round-trips and resolves after a restore.
func TestSnapshotOmitsArnIndexOfDeletingStream(t *testing.T) {
	ctx := context.Background()
	m, clk := newSettleMock(t)

	for _, name := range []string{"gone", "kept"} {
		if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: name, ShardCount: 1}); err != nil {
			t.Fatalf("CreateStream %s: %v", name, err)
		}
	}

	clk.Advance(2 * time.Second)

	if err := m.DeleteStream(ctx, "gone", "", false); err != nil {
		t.Fatalf("DeleteStream: %v", err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if strings.Contains(string(raw.State), "stream/gone") {
		t.Fatalf("snapshot still carries the DELETING stream's ARN index entry: %s", raw.State)
	}

	restored := kinesis.New(config.NewOptions())
	if err := restored.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	sum, err := m.DescribeStreamSummary(ctx, "kept", "")
	if err != nil {
		t.Fatalf("DescribeStreamSummary: %v", err)
	}

	if _, err := restored.DescribeStreamSummary(ctx, "", sum.StreamARN); err != nil {
		t.Fatalf("restored stream not resolvable by ARN: %v", err)
	}
}

func TestSubscribeToShardSecondWithinFiveSecondsRejected(t *testing.T) {
	ctx := context.Background()
	m, clk := newMockClock(t)

	shardID := seedShard(t, ctx, m, 0)
	consumer := subscribeFixture(t, ctx, m)
	in := driver.SubscribeToShardInput{ConsumerARN: consumer, ShardID: shardID, StartingPositionType: driver.IteratorLatest}

	if _, err := m.SubscribeToShard(ctx, in); err != nil {
		t.Fatalf("first SubscribeToShard: %v", err)
	}

	clk.Advance(4 * time.Second)

	if _, err := m.SubscribeToShard(ctx, in); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("second SubscribeToShard within 5s = %v, want ResourceInUse", err)
	}

	renewal := in
	renewal.Renewal = true

	if _, err := m.SubscribeToShard(ctx, renewal); err != nil {
		t.Fatalf("renewal SubscribeToShard: %v", err)
	}

	clk.Advance(time.Second)

	if _, err := m.SubscribeToShard(ctx, in); err != nil {
		t.Fatalf("SubscribeToShard after 5s: %v", err)
	}

	// Deregistering clears the window for a re-registered consumer.
	if err := m.DeregisterStreamConsumer(ctx, "", "", consumer); err != nil {
		t.Fatalf("Deregister: %v", err)
	}
}

func TestConsumerTagsLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newMockClock(t)

	_ = seedShard(t, ctx, m, 0)
	consumer := subscribeFixture(t, ctx, m)

	if err := m.TagResource(ctx, consumer, map[string]string{"a": "1", "b": "2"}); err != nil {
		t.Fatalf("TagResource consumer: %v", err)
	}

	if err := m.UntagResource(ctx, consumer, []string{"b"}); err != nil {
		t.Fatalf("UntagResource consumer: %v", err)
	}

	tags, err := m.ListTagsForResource(ctx, consumer)
	if err != nil || len(tags) != 1 || tags["a"] != "1" {
		t.Fatalf("consumer tags = %v, %v; want a=1", tags, err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	m2, _ := newMockClock(t)
	if err := m2.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if tags, err = m2.ListTagsForResource(ctx, consumer); err != nil || tags["a"] != "1" {
		t.Fatalf("restored consumer tags = %v, %v; want a=1", tags, err)
	}

	if err := m.DeregisterStreamConsumer(ctx, "", "", consumer); err != nil {
		t.Fatalf("Deregister: %v", err)
	}

	if _, err := m.ListTagsForResource(ctx, consumer); !cerrors.IsNotFound(err) {
		t.Fatalf("tags of deregistered consumer = %v, want NotFound", err)
	}
}

func TestTagLimitAndActiveGatingUnderAsyncSettle(t *testing.T) {
	ctx := context.Background()
	m, clk := newSettleMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	ops := map[string]func() error{
		"AddTagsToStream":      func() error { return m.AddTagsToStream(ctx, "s", "", map[string]string{"k": "v"}) },
		"RemoveTagsFromStream": func() error { return m.RemoveTagsFromStream(ctx, "s", "", []string{"k"}) },
		"EnableEnhancedMonitoring": func() error {
			_, _, err := m.EnableEnhancedMonitoring(ctx, "s", "", []string{"ALL"})
			return err
		},
		"DisableEnhancedMonitoring": func() error {
			_, _, err := m.DisableEnhancedMonitoring(ctx, "s", "", []string{"ALL"})
			return err
		},
		"UpdateMaxRecordSize":        func() error { return m.UpdateMaxRecordSize(ctx, "s", "", 2048) },
		"UpdateStreamWarmThroughput": func() error { return m.UpdateStreamWarmThroughput(ctx, "s", "", 10) },
	}

	for name, op := range ops {
		if err := op(); !cerrors.IsFailedPrecondition(err) {
			t.Fatalf("%s while CREATING = %v, want ResourceInUse", name, err)
		}
	}

	clk.Advance(2 * time.Second)

	for name, op := range ops {
		if err := op(); err != nil {
			t.Fatalf("%s while ACTIVE: %v", name, err)
		}

		// Warm throughput change leaves the stream UPDATING; let it settle.
		clk.Advance(2 * time.Second)
	}

	tags := map[string]string{}
	for i := range 51 {
		tags[string(rune('a'+i/26))+string(rune('a'+i%26))] = "v"
	}

	err := m.AddTagsToStream(ctx, "s", "", tags)

	var apiErr *driver.APIError
	if !errors.As(err, &apiErr) || apiErr.Exception != driver.ExLimitExceeded {
		t.Fatalf("51 tags = %v, want LimitExceededException", err)
	}
}

func TestStreamUpdatingAfterReshardUnderAsyncSettle(t *testing.T) {
	ctx := context.Background()
	m, clk := newSettleMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	clk.Advance(2 * time.Second)

	if err := m.StartStreamEncryption(ctx, "s", "", driver.EncryptionKMS, "alias/aws/kinesis"); err != nil {
		t.Fatalf("StartStreamEncryption: %v", err)
	}

	if got := streamStatus(t, m, "s"); got != driver.StatusUpdating {
		t.Fatalf("status = %s, want UPDATING", got)
	}

	if err := m.AddTagsToStream(ctx, "s", "", map[string]string{"k": "v"}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("AddTagsToStream while UPDATING = %v, want ResourceInUse", err)
	}

	clk.Advance(2 * time.Second)

	if got := streamStatus(t, m, "s"); got != driver.StatusActive {
		t.Fatalf("status = %s, want ACTIVE", got)
	}
}
