package kinesis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awseventstream"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	kinesisdriver "github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

const eventTypeSubscribe = "SubscribeToShardEvent"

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

// subscribeToShard handles Kinesis_20131202.SubscribeToShard. It opens the
// subscription on the driver and frames each of its events on an
// application/vnd.amazon.eventstream response, until the subscription ends,
// the client disconnects or the server begins shutting down.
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

	sub := res.Subscription
	defer sub.Close()

	pushSubscription(r.Context(), startEventStream(w), sub, res)
}

// pushSubscription writes ev and every later event of sub. An error that ends
// the subscription is pushed as an in-stream exception.
func pushSubscription(
	ctx context.Context, es *awseventstream.Writer, sub kinesisdriver.ShardSubscription, ev *kinesisdriver.SubscribeToShardResult,
) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stop := context.AfterFunc(wire.Shutdown(ctx), cancel)
	defer stop()

	// The stream only reads and stays open for minutes, so the request's write
	// scope stays parked to the end.
	_ = snapshot.Park(ctx)

	for {
		if writeSubscribeEvent(es, ev) != nil {
			return
		}

		next, err := sub.Next(ctx)
		if errors.Is(err, io.EOF) {
			return
		}

		if err != nil {
			writeException(es, err)

			return
		}

		ev = next
	}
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
	exType := streamErrorTable().Resolve(err).Type

	var apiErr *kinesisdriver.APIError
	if errors.As(err, &apiErr) {
		exType = apiErr.Exception
	}

	payload, mErr := json.Marshal(map[string]string{"message": cerrors.Message(err)})
	if mErr != nil {
		return
	}

	_ = es.Exception(exType, payload)
}
