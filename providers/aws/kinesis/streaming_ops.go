package kinesis

import (
	"time"

	driver "github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

// subscriptionHeartbeat is how long an idle subscription goes without an event
// before it gets an empty one. Real enhanced fan-out keeps sending empty
// SubscribeToShardEvents (roughly every 5s) that carry the continuation and
// MillisBehindLatest, and KCL 2.x restarts a subscription that delivers nothing
// for about 35s.
const subscriptionHeartbeat = 5 * time.Second

// stampEvent sets the read time and, on a renewal that found nothing new on an
// open shard within one heartbeat of the last pushed event, marks it idle.
func stampEvent(in *driver.SubscribeToShardInput, res *driver.SubscribeToShardResult, now time.Time) {
	res.At = now
	res.Idle = in.Renewal && len(res.Records) == 0 && res.ContinuationSequenceNumber != "" &&
		now.Sub(in.LastEventAt) < subscriptionHeartbeat
}
