package driver

// StreamShardID is the emulator's single, always-open DynamoDB Streams shard.
// AWS's real ShardId shape enforces a minimum length of 28 characters
// ("shardId-<20-digit-epoch-ms>-<8-hex-char-suffix>"); a shorter placeholder
// (e.g. "shard-000") is rejected client-side by the AWS SDK/CLI's own request
// validation before the request is ever sent, so GetShardIterator can never be
// called against it. The value mirrors real DynamoDB's format and length.
const StreamShardID = "shardId-00000001700000000000-00000001"
