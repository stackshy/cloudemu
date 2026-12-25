// Package kinesis provides an in-memory mock implementation of AWS Kinesis Data
// Streams: streams partitioned into shards by MD5 hash-key range, records with
// per-stream monotonic sequence numbers, opaque shard iterators, enhanced
// fan-out consumers, encryption, tags, and resource policies.
package kinesis

import (
	"context"
	"crypto/md5" //nolint:gosec // MD5 is the Kinesis partition-key hash, not used for security
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Compile-time check that Mock implements driver.Kinesis.
var _ driver.Kinesis = (*Mock)(nil)

const (
	defaultRetentionHours = 24
	minRetentionHours     = 24
	maxRetentionHours     = 8760
	// seqPrefix pads sequence numbers to a fixed 56-char width so string and
	// numeric ordering agree; the trailing counter is zero-padded to seqWidth
	// digits, wide enough to hold any int64 counter without collision.
	seqPrefix   = "495900000000000000000000000000000000"
	seqWidth    = 20
	shardIDFmt  = "shardId-%012d"
	hashKeyBits = 128
	base10      = 10
	// onDemandStartShards is the shard count an on-demand stream starts with.
	onDemandStartShards = 4
	// maxTargetShardCount / shardScaleFactor bound a single UpdateShardCount call:
	// AWS caps the target at 10000 and permits scaling by at most a factor of two.
	maxTargetShardCount = 10000
	shardScaleFactor    = 2
)

// shardState is a shard plus its stored records and open/closed flag. createdAt
// and closedAt (zero while open) time-stamp the shard's lifetime so ListShards
// can honor the timestamp-based ShardFilter types.
type shardState struct {
	shard driver.Shard
	// records is append-only: a writer appends past the length every
	// published copy sees, so clones share the array.
	records   []driver.Record //clonegen:share
	closed    bool
	createdAt time.Time
	closedAt  time.Time
}

// streamData is the full server-side state of a stream.
type streamData struct {
	desc      driver.StreamDescription
	shards    []*shardState
	consumers map[string]*driver.Consumer
	tags      map[string]string
	// consumerTags holds tags on stream consumers, keyed by consumer name.
	consumerTags map[string]map[string]string
	// lastSubscribe is when each consumer+shard last opened a fresh
	// SubscribeToShard subscription (transient, not snapshotted).
	lastSubscribe map[string]time.Time
	policy        string
	maxRecKiB     int32
	warmMiBps     int32
	seq           int64 // per-stream monotonic sequence counter
	// createWin overlays CREATING on the stored ACTIVE status for the settle
	// window after CreateStream; deleteWin (with deleting set) reports DELETING
	// until the stream is purged. Both are inactive unless config.AsyncSettle
	// is on, and are transient (not snapshotted), like every settle window.
	createWin settle.Window
	// updateWin overlays UPDATING after a reshard, encryption change or
	// warm-throughput change under AsyncSettle.
	updateWin settle.Window
	deleteWin settle.Window
	deleting  bool
}

// EventSourceInvoker delivers a Kinesis event batch to whatever Lambda
// event-source-mappings target the stream identified by eventSourceARN. The
// Lambda mock satisfies it, enabling real Kinesis -> Lambda invocation
// (mirroring the DynamoDB Streams / SQS event-source-mapping wiring).
type EventSourceInvoker interface {
	DeliverEventSourceBatch(ctx context.Context, eventSourceARN string, payload []byte) (delivered bool, err error)
}

// Mock is an in-memory implementation of AWS Kinesis Data Streams.
type Mock struct {
	// streams is keyed by stream name; arnToName resolves an ARN to its name.
	streams   *memstore.Store[*streamData]
	arnToName *memstore.Store[string]

	settingsMu sync.RWMutex
	settings   driver.AccountSettings

	// consumerMu guards lastConsumerUnix, the strictly increasing Unix-seconds
	// value handed to each consumer registration so every consumer ARN is unique.
	consumerMu       sync.Mutex
	lastConsumerUnix int64

	// esmInvoker, when wired via SetLambdaInvoker, receives a Kinesis-shaped
	// event batch on every PutRecord(s) so a mapped Lambda actually runs.
	esmInvoker EventSourceInvoker

	// monitoring, when wired via SetMonitoring, receives the stream-level
	// AWS/Kinesis metrics real Kinesis publishes for every put/get.
	monitoring mondriver.Monitoring

	opts *config.Options
}

// New creates a new Kinesis mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		streams:   memstore.New[*streamData](),
		arnToName: memstore.New[string](),
		settings:  driver.AccountSettings{CommitmentStatus: "DISABLED"},
		opts:      opts,
	}
}

// SetLambdaInvoker wires the Lambda backend so records written to a stream
// invoke the stream's event-source-mapping targets.
func (m *Mock) SetLambdaInvoker(i EventSourceInvoker) {
	m.esmInvoker = i
}

// deliverToLambda delivers a batch of just-appended records to the Lambda
// event-source-mappings targeting the stream, as a real Kinesis ESM poller
// would. It runs after the stream lock is released so a mapped Lambda may
// safely call back into Kinesis, and always on a fresh background context that
// carries forward only the re-entrant delivery depth (internal/recursionguard):
// InvokeExternal's guard, the single choke point every delivery funnels
// through, bounds a handler that writes back into its own source stream. A
// no-op when no invoker is wired or the batch is empty.
func (m *Mock) deliverToLambda(callerCtx context.Context, streamARN string, recs []driver.LambdaEventRecord) {
	if m.esmInvoker == nil || len(recs) == 0 {
		return
	}

	ctx := recursionguard.WithDepth(context.Background(), recursionguard.Depth(callerCtx))
	region := regionctx.RegionOr(callerCtx, m.opts.Region)
	payload := driver.BuildLambdaKinesisEvent(streamARN, region, recs)
	_, _ = m.esmInvoker.DeliverEventSourceBatch(ctx, streamARN, payload)
}

func (m *Mock) streamARN(ctx context.Context, name string) string {
	return idgen.AWSARN("kinesis", regionctx.RegionOr(ctx, m.opts.Region), m.opts.AccountID, "stream/"+name)
}

// consumerARN builds an enhanced-fan-out consumer ARN. Real Kinesis appends the
// consumer's creation timestamp (Unix seconds) to the ARN, the documented
// Consumer.ConsumerARN pattern ends in ":[0-9]+", so that recreating a consumer
// with the same name yields a distinct ARN.
func (m *Mock) consumerARN(ctx context.Context, streamName, consumerName string, createdAt time.Time) string {
	return idgen.AWSARN("kinesis", regionctx.RegionOr(ctx, m.opts.Region), m.opts.AccountID,
		fmt.Sprintf("stream/%s/consumer/%s:%d", streamName, consumerName, createdAt.Unix()))
}

func (m *Mock) now() time.Time {
	return m.opts.Clock.Now().UTC()
}

// nextConsumerCreation returns the creation time for a new consumer as a strictly
// increasing whole-second value. Real Kinesis embeds the creation timestamp
// (Unix seconds) in the consumer ARN and guarantees a delete+re-register yields a
// distinct ARN; it avoids collisions only because registration passes through a
// CREATING state over wall-clock time. cloudemu registers instantly, so two
// same-second cycles for one name would otherwise mint identical ARNs. Advancing
// the suffix to at least one second past the previously issued value preserves the
// realistic ~10-digit seconds format while guaranteeing a unique, strictly greater
// ARN per registration. The returned time is used for both the ARN suffix and
// ConsumerCreationTimestamp so the two always agree.
func (m *Mock) nextConsumerCreation() time.Time {
	m.consumerMu.Lock()
	defer m.consumerMu.Unlock()

	unix := m.now().Unix()
	if unix <= m.lastConsumerUnix {
		unix = m.lastConsumerUnix + 1
	}

	m.lastConsumerUnix = unix

	return time.Unix(unix, 0).UTC()
}

// resolve finds a stream by name or ARN (name takes precedence when both set).
func (m *Mock) resolve(name, arn string) (*streamData, error) {
	if name == "" && arn != "" {
		n, ok := m.arnToName.Get(arn)
		if !ok {
			return nil, errNotFoundName(arn)
		}

		name = n
	}

	sd, ok := m.lookup(name)
	if !ok {
		return nil, errNotFoundName(name)
	}

	return sd, nil
}

// nextSeq returns the next monotonic sequence number string for a stream.
func (sd *streamData) nextSeq() string {
	sd.seq++

	return formatSeq(sd.seq)
}

// edit applies fn to a copy of the stream sd and stores the copy when fn
// succeeds.
func (m *Mock) edit(sd *streamData, fn func(*streamData) error) error {
	name := sd.desc.StreamName

	found, err := m.streams.Mutate(name, func(p **streamData) error {
		return fn(*p)
	})
	if !found {
		return errNotFoundName(name)
	}

	return err
}

func formatSeq(n int64) string {
	return seqPrefix + fmt.Sprintf("%0*d", seqWidth, n)
}

// hashKeyOf returns the 128-bit MD5 hash of a partition key as a decimal string.
func hashKeyOf(partitionKey string) string {
	sum := md5.Sum([]byte(partitionKey)) //nolint:gosec // partition-key hashing, not security
	return new(big.Int).SetBytes(sum[:]).String()
}

// maxHashKey returns 2^128 - 1 as a big.Int.
func maxHashKey() *big.Int {
	return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), hashKeyBits), big.NewInt(1))
}

func copyTags(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}
