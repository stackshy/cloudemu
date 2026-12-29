package driver

import "context"

// StreamShardID is the emulator's single, always-open DynamoDB Streams shard.
// AWS's real ShardId shape enforces a minimum length of 28 characters
// ("shardId-<20-digit-epoch-ms>-<8-hex-char-suffix>"); a shorter placeholder
// (e.g. "shard-000") is rejected client-side by the AWS SDK/CLI's own request
// validation before the request is ever sent, so GetShardIterator can never be
// called against it. The value mirrors real DynamoDB's format and length.
const StreamShardID = "shardId-00000001700000000000-00000001"

// The shard iterator types of DynamoDB Streams.
const (
	IteratorTrimHorizon         = "TRIM_HORIZON"
	IteratorLatest              = "LATEST"
	IteratorAtSequenceNumber    = "AT_SEQUENCE_NUMBER"
	IteratorAfterSequenceNumber = "AFTER_SEQUENCE_NUMBER"
)

// ShardIteratorRequest names a place in a shard of a DynamoDB stream.
type ShardIteratorRequest struct {
	StreamARN      string
	ShardID        string
	Type           string
	SequenceNumber string
}

// ShardPosition is where a read of a stream starts. After is the token
// GetStreamRecords takes: empty is the oldest record.
type ShardPosition struct {
	Table string
	After string
}

// ShardPositioner is an OPTIONAL capability, discovered by type assertion: AWS
// DynamoDB Streams reads a shard from an iterator.
type ShardPositioner interface {
	FindShardPosition(ctx context.Context, req *ShardIteratorRequest) (ShardPosition, error)
}
