package driver

import "context"

// ShardSubscription is an open enhanced fan-out subscription. Its first event
// is the SubscribeToShardResult it came with; Next returns the later ones. It
// is for one reader.
type ShardSubscription interface {
	// Next waits for the next event: new records, a heartbeat of an idle shard
	// or the end of the shard. The error is io.EOF when the subscription ended
	// without one: its 5 minutes are over, the shard was read to its end, the
	// service was closed, or ctx ended. Any other error is the exception that
	// ends the event stream.
	Next(ctx context.Context) (*SubscribeToShardResult, error)
	// Close ends the subscription. It is safe to call more than once.
	Close()
}
