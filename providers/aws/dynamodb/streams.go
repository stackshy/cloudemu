package dynamodb

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

var _ driver.ShardPositioner = (*Mock)(nil)

// FindShardPosition resolves a GetShardIterator request. LATEST starts past the
// newest record, and AT_SEQUENCE_NUMBER before the named one, which it includes.
//
//cloudemu:name FindStream
func (m *Mock) FindShardPosition(ctx context.Context, req *driver.ShardIteratorRequest) (driver.ShardPosition, error) {
	cfg, err := m.FindStream(ctx, req.StreamARN)
	if err != nil {
		return driver.ShardPosition{}, err
	}

	// A stream has a single shard here.
	if req.ShardID != driver.StreamShardID {
		return driver.ShardPosition{}, cerrors.Newf(cerrors.NotFound, "shard %s not found on stream", req.ShardID)
	}

	at := driver.ShardPosition{Table: cfg.Name}

	switch req.Type {
	case driver.IteratorTrimHorizon:
	case driver.IteratorLatest:
		at.After = m.newestSequence(cfg.Name)
	case driver.IteratorAfterSequenceNumber:
		at.After = req.SequenceNumber
	case driver.IteratorAtSequenceNumber:
		at.After = predecessorSequence(req.SequenceNumber)
	default:
		return driver.ShardPosition{}, cerrors.Newf(cerrors.InvalidArgument, "invalid ShardIteratorType %q", req.Type)
	}

	return at, nil
}

// newestSequence is the sequence number of the newest record in the stream of a
// table, empty when it has none.
func (m *Mock) newestSequence(table string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, ok := m.tables[table]
	if !ok || len(td.streamRecords) == 0 {
		return ""
	}

	return td.streamRecords[len(td.streamRecords)-1].SequenceNumber
}

// predecessorSequence returns the number before seq. Sequence numbers count up
// from 1, so the first one, or a text that is no number, gives the start of the
// stream.
func predecessorSequence(seq string) string {
	n, err := strconv.ParseInt(seq, 10, 64)
	if err != nil || n <= 1 {
		return ""
	}

	return strconv.FormatInt(n-1, 10)
}
