package kinesis

import (
	"context"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

// RegisterStreamConsumer registers an enhanced fan-out consumer on a stream.
func (m *Mock) RegisterStreamConsumer(
	_ context.Context, streamARN, consumerName string, tags map[string]string,
) (*driver.Consumer, error) {
	if consumerName == "" {
		return nil, invalidArg("ConsumerName is required")
	}

	sd, err := m.resolve("", streamARN)
	if err != nil {
		return nil, err
	}

	if len(tags) > maxTagsPerResource {
		return nil, limitExceeded("a resource can have at most %d tags, got %d", maxTagsPerResource, len(tags))
	}

	var out driver.Consumer

	err = m.edit(sd, func(cur *streamData) error {
		if _, exists := cur.consumers[consumerName]; exists {
			return errInUse("consumer %q already exists on the stream", consumerName)
		}

		createdAt := m.nextConsumerCreation()
		c := &driver.Consumer{
			ConsumerName:              consumerName,
			ConsumerARN:               m.consumerARN(cur.desc.StreamName, consumerName, createdAt),
			ConsumerStatus:            driver.ConsumerActive,
			ConsumerCreationTimestamp: createdAt,
			StreamARN:                 cur.desc.StreamARN,
		}

		if cur.consumers == nil {
			cur.consumers = map[string]*driver.Consumer{}
		}

		cur.consumers[consumerName] = c

		if len(tags) > 0 {
			if cur.consumerTags == nil {
				cur.consumerTags = map[string]map[string]string{}
			}

			cur.consumerTags[consumerName] = copyTags(tags)
		}

		out = *c

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// DeregisterStreamConsumer removes a consumer by name or ARN.
func (m *Mock) DeregisterStreamConsumer(_ context.Context, streamARN, consumerName, consumerARN string) error {
	sd, name, err := m.findConsumerStream(streamARN, consumerName, consumerARN)
	if err != nil {
		return err
	}

	return m.edit(sd, func(cur *streamData) error {
		c, ok := cur.consumers[name]
		if !ok {
			return errNotFound("consumer %q not found", name)
		}

		delete(cur.consumers, name)
		delete(cur.consumerTags, name)
		forgetSubscriptions(cur, c.ConsumerARN)

		return nil
	})
}

// DescribeStreamConsumer returns a consumer by name or ARN.
func (m *Mock) DescribeStreamConsumer(
	_ context.Context, streamARN, consumerName, consumerARN string,
) (*driver.Consumer, error) {
	sd, name, err := m.findConsumerStream(streamARN, consumerName, consumerARN)
	if err != nil {
		return nil, err
	}

	c, ok := sd.consumers[name]
	if !ok {
		return nil, errNotFound("consumer %q not found", name)
	}

	out := *c

	return &out, nil
}

// ListStreamConsumers lists a stream's consumers, ordered by name and paginated
// by maxResults (a returned NextToken resumes after the last consumer name).
func (m *Mock) ListStreamConsumers(
	_ context.Context, streamARN, nextToken string, maxResults int32,
) ([]driver.Consumer, string, error) {
	sd, err := m.resolve("", streamARN)
	if err != nil {
		return nil, "", err
	}

	names := make([]string, 0, len(sd.consumers))
	for name := range sd.consumers {
		names = append(names, name)
	}

	sort.Strings(names)

	maxOut := len(names)
	if maxResults > 0 && int(maxResults) < maxOut {
		maxOut = int(maxResults)
	}

	out := make([]driver.Consumer, 0, maxOut)
	started := nextToken == ""

	for _, name := range names {
		if !started {
			if name == nextToken {
				started = true
			}

			continue
		}

		if len(out) == maxOut {
			return out, out[len(out)-1].ConsumerName, nil
		}

		out = append(out, *sd.consumers[name])
	}

	return out, "", nil
}

// SubscribeToShard resolves the consumer's stream and shard, reads the shard's
// records from the requested starting position, and returns them with a
// continuation sequence number for resuming the subscription. It reuses the same
// position resolution as GetShardIterator so all StartingPosition types behave
// consistently with the polling path. The result carries the open subscription,
// which reads the later events.
//
//nolint:gocritic // in is the public SubscribeToShard input, taken by value to match the driver API
func (m *Mock) SubscribeToShard(
	_ context.Context, in driver.SubscribeToShardInput,
) (*driver.SubscribeToShardResult, error) {
	if in.ConsumerARN == "" {
		return nil, invalidArg("ConsumerARN is required")
	}

	if in.ShardID == "" {
		return nil, invalidArg("ShardId is required")
	}

	sd, _, err := m.findConsumerStream("", "", in.ConsumerARN)
	if err != nil {
		return nil, err
	}

	var (
		res *driver.SubscribeToShardResult
		now time.Time
	)

	err = m.edit(sd, func(cur *streamData) (serr error) {
		if res, serr = m.readShard(cur, &in); serr != nil || in.Renewal {
			return serr
		}

		now = m.now()

		return admitSubscription(cur, in.ConsumerARN, in.ShardID, now)
	})
	if err != nil {
		return nil, err
	}

	if !in.Renewal {
		first := *res
		res.Subscription = &subscription{
			m: m, consumerARN: in.ConsumerARN, shardID: in.ShardID, openedAt: now, closed: newSignal(), last: &first,
		}
	}

	return res, nil
}

// readShard reads the next event of a subscription on sd.
func (m *Mock) readShard(sd *streamData, in *driver.SubscribeToShardInput) (*driver.SubscribeToShardResult, error) {
	shard := findShardByID(sd.shards, in.ShardID)
	if shard == nil {
		return nil, errNotFound("shard %q not found", in.ShardID)
	}

	start, err := positionFor(shard, &driver.GetShardIteratorInput{
		ShardIteratorType:      in.StartingPositionType,
		StartingSequenceNumber: in.StartingSequenceNumber,
		Timestamp:              in.StartingTimestamp,
	})
	if err != nil {
		return nil, err
	}

	start = min(start, len(shard.records))
	recs := make([]driver.Record, len(shard.records)-start)
	copy(recs, shard.records[start:])

	res := &driver.SubscribeToShardResult{
		Records:                    recs,
		ContinuationSequenceNumber: continuationSeq(shard, start, recs),
		MillisBehindLatest:         0,
	}

	// A closed shard that has been read to its end signals shard end the way
	// real Kinesis does: no continuation sequence number, plus the child shards
	// to subscribe to next (KCL treats exactly this combination as shard end).
	if shard.closed {
		res.ContinuationSequenceNumber = ""
		res.ChildShards = childShardsOf(sd.shards, shard.shard.ShardID)
	}

	stampEvent(in, res, m.now())

	return res, nil
}

// forgetSubscriptions drops the subscriptions of a deregistered
// consumer so a re-registered consumer starts clean.
func forgetSubscriptions(sd *streamData, consumerARN string) {
	prefix := consumerARN + "|"

	maps.DeleteFunc(sd.lastSubscribe, func(k string, _ time.Time) bool { return strings.HasPrefix(k, prefix) })
}

// continuationSeq is the cursor a client passes back as AFTER_SEQUENCE_NUMBER to
// resume a subscription. Real Kinesis notes it "captures your shard progress
// even when no data is written to the shard", so with nothing delivered it is
// the record just before the read position (not the shard start, which would
// replay a LATEST/AT_TIMESTAMP subscription from the beginning), or the shard's
// starting sequence number when the position is the very start of the shard.
func continuationSeq(shard *shardState, start int, recs []driver.Record) string {
	if n := len(recs); n > 0 {
		return recs[n-1].SequenceNumber
	}

	if start > 0 {
		return shard.records[start-1].SequenceNumber
	}

	return shard.shard.SequenceNumberRange.StartingSequenceNumber
}

// findConsumerStream resolves the stream + consumer name from any combination of
// stream ARN, consumer name, and consumer ARN.
func (m *Mock) findConsumerStream(streamARN, consumerName, consumerARN string) (*streamData, string, error) {
	if streamARN != "" {
		sd, err := m.resolve("", streamARN)
		if err != nil {
			return nil, "", err
		}

		if consumerName != "" {
			return sd, consumerName, nil
		}
	}

	// Fall back to scanning by consumer ARN.
	if consumerARN != "" {
		for _, sd := range m.liveStreams() {
			for name, c := range sd.consumers {
				if c.ConsumerARN == consumerARN {
					return sd, name, nil
				}
			}
		}

		return nil, "", errNotFound("consumer %q not found", consumerARN)
	}

	if streamARN != "" && consumerName != "" {
		sd, err := m.resolve("", streamARN)

		return sd, consumerName, err
	}

	return nil, "", invalidArg("ConsumerName or ConsumerARN is required")
}
