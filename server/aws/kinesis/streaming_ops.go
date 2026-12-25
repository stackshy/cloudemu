package kinesis

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awseventstream"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	kinesisdriver "github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

const (
	eventTypeSubscribe = "SubscribeToShardEvent"

	// defaultSubscriptionLifetime is how long one SubscribeToShard connection
	// stays open: real Kinesis pushes events "for up to 5 minutes, after which
	// time you need to call SubscribeToShard again to renew the subscription".
	defaultSubscriptionLifetime = 5 * time.Minute
	// defaultSubscriptionPoll is how often an open subscription checks the shard
	// for newly written records to push.
	defaultSubscriptionPoll = 200 * time.Millisecond
	// defaultSubscriptionHeartbeat is how long an idle subscription goes without
	// an event before it pushes an empty one. Real enhanced fan-out keeps sending
	// empty SubscribeToShardEvents (roughly every 5s) that carry the
	// continuation and MillisBehindLatest, and KCL 2.x restarts a subscription
	// that delivers nothing for ~35s.
	defaultSubscriptionHeartbeat = 5 * time.Second
)

// startingPositionJSON is the {Type,SequenceNumber,Timestamp} wire shape of a
// SubscribeToShard StartingPosition. Timestamp is epoch seconds.
type startingPositionJSON struct {
	Type           string   `json:"Type"`
	SequenceNumber string   `json:"SequenceNumber"`
	Timestamp      *float64 `json:"Timestamp"`
}

type subscribeToShardRequest struct {
	ConsumerARN      string               `json:"ConsumerARN"`
	ShardID          string               `json:"ShardId"`
	StartingPosition startingPositionJSON `json:"StartingPosition"`
}

// subscribeToShardEventJSON is the JSON payload of one SubscribeToShardEvent
// frame. Data on each record is a base64 blob (encoding/json renders []byte as
// base64), matching the SDK's blob decoding.
type subscribeToShardEventJSON struct {
	Records                    []recordJSON     `json:"Records"`
	ContinuationSequenceNumber *string          `json:"ContinuationSequenceNumber,omitempty"`
	MillisBehindLatest         int64            `json:"MillisBehindLatest"`
	ChildShards                []childShardJSON `json:"ChildShards,omitempty"`
}

// subscribeToShard handles Kinesis_20131202.SubscribeToShard. It resolves the
// subscription against the driver, then holds an
// application/vnd.amazon.eventstream response open, pushing a
// SubscribeToShardEvent for the records available now and another whenever new
// records land, until the shard ends, the subscription lifetime (5 minutes)
// elapses, or the client disconnects.
func (h *Handler) subscribeToShard(w http.ResponseWriter, r *http.Request) {
	var req subscribeToShardRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidArgumentException", err.Error())

		return
	}

	var ts time.Time
	if req.StartingPosition.Timestamp != nil {
		ts = time.Unix(int64(*req.StartingPosition.Timestamp), 0).UTC()
	}

	res, err := h.kinesis.SubscribeToShard(r.Context(), kinesisdriver.SubscribeToShardInput{
		ConsumerARN:            req.ConsumerARN,
		ShardID:                req.ShardID,
		StartingPositionType:   req.StartingPosition.Type,
		StartingSequenceNumber: req.StartingPosition.SequenceNumber,
		StartingTimestamp:      ts,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	es := startEventStream(w)
	if writeSubscribeEvent(es, res) != nil || res.ContinuationSequenceNumber == "" {
		return
	}

	h.pushSubscription(r.Context(), es, req.ConsumerARN, req.ShardID, res.ContinuationSequenceNumber)
}

// pushSubscription keeps a subscription live: every poll interval it reads the
// records written after the continuation cursor and pushes them as one event,
// and an idle shard still gets an empty event every heartbeat interval. It runs
// on the request goroutine (no goroutines to leak) and returns when the client
// goes away (ctx), the server begins shutting down, the lifetime elapses, the
// shard ends, the write fails, or the shard/consumer disappears (pushed as an
// in-stream exception).
func (h *Handler) pushSubscription(ctx context.Context, es *awseventstream.Writer, consumerARN, shardID, cont string) {
	// The stream stays open for minutes, so the request's write scope stays
	// parked to the end. Each poll is one self-contained driver call.
	_ = snapshot.Park(ctx)

	lifetime := time.NewTimer(h.subscriptionLifetime)
	defer lifetime.Stop()

	tick := time.NewTicker(h.subscriptionPoll)
	defer tick.Stop()

	shutdown := wire.ShutdownSignal(ctx)
	lastEvent := time.Now()

	for awaitTick(ctx, shutdown, lifetime.C, tick.C) {
		res, err := h.kinesis.SubscribeToShard(ctx, kinesisdriver.SubscribeToShardInput{
			ConsumerARN:            consumerARN,
			ShardID:                shardID,
			StartingPositionType:   kinesisdriver.IteratorAfterSequenceNumber,
			StartingSequenceNumber: cont,
			Renewal:                true,
		})
		if err != nil {
			writeException(es, err)

			return
		}

		// Nothing new on an open shard: keep waiting rather than pushing an
		// empty event every tick, but send one once the heartbeat interval has
		// passed so an idle subscription still shows progress.
		if idleWithinHeartbeat(res, lastEvent, h.subscriptionHeartbeat) {
			continue
		}

		if writeSubscribeEvent(es, res) != nil || res.ContinuationSequenceNumber == "" {
			return
		}

		lastEvent = time.Now()
		cont = res.ContinuationSequenceNumber
	}
}

// awaitTick blocks until the next poll tick and reports true, or reports false
// once the client goes away, the server begins shutting down, or the
// subscription lifetime elapses.
func awaitTick(ctx context.Context, shutdown <-chan struct{}, lifetime, tick <-chan time.Time) bool {
	select {
	case <-ctx.Done():
		return false
	case <-shutdown:
		return false
	case <-lifetime:
		return false
	case <-tick:
		return true
	}
}

// idleWithinHeartbeat reports whether a poll found nothing new on an open shard
// and the last event went out less than one heartbeat ago, so nothing needs
// pushing yet.
func idleWithinHeartbeat(res *kinesisdriver.SubscribeToShardResult, lastEvent time.Time, heartbeat time.Duration) bool {
	return len(res.Records) == 0 && res.ContinuationSequenceNumber != "" && time.Since(lastEvent) < heartbeat
}

// startEventStream writes the eventstream response headers and the
// initial-response frame the SDK's SubscribeToShard call blocks on.
func startEventStream(w http.ResponseWriter) *awseventstream.Writer {
	// Deliberately do NOT force "Connection: close" here. Closing the connection
	// as the handler returns races the client's in-flight read of the final
	// frame, intermittently dropping it under CI load; normal keep-alive chunked
	// termination delivers every frame first. Any later teardown of the pooled
	// connection surfaces as a benign "use of closed network connection" that the
	// stream tests tolerate, never as lost data.
	es := awseventstream.Start(w)

	// The SDK's SubscribeToShard call blocks until it reads the initial-response
	// event, so emit it (empty SubscribeToShardOutput body) before any data.
	_ = es.Event(awseventstream.InitialResponse, []byte("{}"))

	return es
}

// writeSubscribeEvent frames res as one SubscribeToShardEvent. An empty
// continuation (shard end) is omitted on the wire, i.e. null, with ChildShards.
func writeSubscribeEvent(es *awseventstream.Writer, res *kinesisdriver.SubscribeToShardResult) error {
	ev := subscribeToShardEventJSON{
		Records:            recordsToWire(res.Records),
		MillisBehindLatest: res.MillisBehindLatest,
		ChildShards:        childShardsToWire(res.ChildShards),
	}

	if res.ContinuationSequenceNumber != "" {
		ev.ContinuationSequenceNumber = &res.ContinuationSequenceNumber
	}

	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	return es.Event(eventTypeSubscribe, payload)
}

// writeException pushes err as an in-stream exception event (the
// SubscribeToShardEventStream carries ResourceNotFoundException,
// ResourceInUseException, ... members), which the SDK surfaces from Err().
func writeException(es *awseventstream.Writer, err error) {
	exType := "InternalFailureException"

	var apiErr *kinesisdriver.APIError

	switch {
	case errors.As(err, &apiErr):
		exType = apiErr.Exception
	case cerrors.IsNotFound(err):
		exType = "ResourceNotFoundException"
	case cerrors.IsAlreadyExists(err), cerrors.IsFailedPrecondition(err):
		exType = "ResourceInUseException"
	}

	payload, mErr := json.Marshal(map[string]string{"message": cerrors.Message(err)})
	if mErr != nil {
		return
	}

	_ = es.Exception(exType, payload)
}
