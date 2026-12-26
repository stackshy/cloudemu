// Package kinesis implements the AWS Kinesis Data Streams JSON 1.1 protocol as a
// server.Handler. Point the real aws-sdk-go-v2/service/kinesis client (or the
// `aws kinesis` CLI) at a Server registered with this handler and stream
// operations run against an in-memory Kinesis driver.
//
// Kinesis uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on the
// X-Amz-Target header, prefix "Kinesis_20131202.").
package kinesis

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	kinesisdriver "github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

const targetPrefix = "Kinesis_20131202."

// Handler serves Kinesis JSON-RPC requests against a Kinesis driver.
type Handler struct {
	kinesis kinesisdriver.Kinesis
	routes  map[string]http.HandlerFunc

	// subscriptionLifetime bounds one SubscribeToShard connection and
	// subscriptionPoll is how often it pushes newly arrived records; see
	// streaming_ops.go. Tests shorten them so they never wait real minutes.
	subscriptionLifetime time.Duration
	subscriptionPoll     time.Duration
}

// New returns a Kinesis handler backed by d.
func New(d kinesisdriver.Kinesis) *Handler {
	h := &Handler{
		kinesis:              d,
		subscriptionLifetime: defaultSubscriptionLifetime,
		subscriptionPoll:     defaultSubscriptionPoll,
	}
	h.routes = map[string]http.HandlerFunc{
		"CreateStream":                  h.createStream,
		"DeleteStream":                  h.deleteStream,
		"DescribeStream":                h.describeStream,
		"DescribeStreamSummary":         h.describeStreamSummary,
		"ListStreams":                   h.listStreams,
		"IncreaseStreamRetentionPeriod": h.increaseRetention,
		"DecreaseStreamRetentionPeriod": h.decreaseRetention,
		"UpdateShardCount":              h.updateShardCount,
		"UpdateStreamMode":              h.updateStreamMode,
		"MergeShards":                   h.mergeShards,
		"SplitShard":                    h.splitShard,
		"StartStreamEncryption":         h.startStreamEncryption,
		"StopStreamEncryption":          h.stopStreamEncryption,
		"UpdateMaxRecordSize":           h.updateMaxRecordSize,
		"UpdateStreamWarmThroughput":    h.updateStreamWarmThroughput,
		"PutRecord":                     h.putRecord,
		"PutRecords":                    h.putRecords,
		"GetShardIterator":              h.getShardIterator,
		"GetRecords":                    h.getRecords,
		"ListShards":                    h.listShards,
		"RegisterStreamConsumer":        h.registerConsumer,
		"DeregisterStreamConsumer":      h.deregisterConsumer,
		"DescribeStreamConsumer":        h.describeConsumer,
		"ListStreamConsumers":           h.listConsumers,
		"SubscribeToShard":              h.subscribeToShard,
		"EnableEnhancedMonitoring":      h.enableMonitoring,
		"DisableEnhancedMonitoring":     h.disableMonitoring,
		"AddTagsToStream":               h.addTags,
		"RemoveTagsFromStream":          h.removeTags,
		"ListTagsForStream":             h.listTagsForStream,
		"TagResource":                   h.tagResource,
		"UntagResource":                 h.untagResource,
		"ListTagsForResource":           h.listTagsForResource,
		"PutResourcePolicy":             h.putResourcePolicy,
		"GetResourcePolicy":             h.getResourcePolicy,
		"DeleteResourcePolicy":          h.deleteResourcePolicy,
		"DescribeLimits":                h.describeLimits,
		"DescribeAccountSettings":       h.describeAccountSettings,
		"UpdateAccountSettings":         h.updateAccountSettings,
	}

	return h
}

// Matches returns true for Kinesis-shaped requests (X-Amz-Target of
// "Kinesis_20131202.<Operation>").
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// signingName is the SigV4 signing name of the service.
const signingName = "kinesis"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches Kinesis operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	awsjson.WriteError(w, http.StatusBadRequest, "UnknownOperationException",
		"unsupported Kinesis operation: "+r.Header.Get("X-Amz-Target"))
}

// resolveStreamIdentity returns the canonical StreamName and StreamARN for a
// stream identified by either field. Several Kinesis responses (UpdateShardCount,
// Enable/DisableEnhancedMonitoring) always carry both identifiers regardless of
// which one the caller supplied in the request, so callers resolve through the
// stream itself rather than echoing back whatever the request happened to set.
func (h *Handler) resolveStreamIdentity(ctx context.Context, name, arn string) (resolvedName, resolvedARN string, err error) {
	s, err := h.kinesis.DescribeStreamSummary(ctx, name, arn)
	if err != nil {
		return "", "", err
	}

	return s.StreamName, s.StreamARN, nil
}

// dispatch decodes a JSON request of type Req, invokes call, and writes the
// returned value as JSON (or maps the error).
func dispatch[Req any](
	h *Handler, w http.ResponseWriter, r *http.Request,
	call func(*Handler, context.Context, *Req) (any, error),
) {
	var req Req
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	out, err := call(h, r.Context(), &req)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, out)
}

// writeErr maps a driver error to the closest Kinesis JSON error type, honoring
// a tagged driver.APIError exception when present.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var apiErr *kinesisdriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteError(w, http.StatusBadRequest, apiErr.Exception, msg)

		return
	}

	switch {
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceNotFoundException", msg)
	case cerrors.IsAlreadyExists(err), cerrors.IsFailedPrecondition(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceInUseException", msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidArgumentException", msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalFailure", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
