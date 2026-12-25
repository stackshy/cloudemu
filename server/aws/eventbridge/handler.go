// Package eventbridge implements the AWS EventBridge JSON-RPC protocol as a
// server.Handler. Point the real aws-sdk-go-v2 EventBridge client at a Server
// registered with this handler and event-bus, rule, target, and event
// operations work against an in-memory eventbus driver.
//
// EventBridge uses the AWS JSON 1.1 wire shape (POST + JSON body, dispatched on
// the X-Amz-Target header), the same family as DynamoDB, SQS, and Secrets
// Manager. Its target prefix ("AWSEvents.") is disjoint from every other JSON
// handler, so registration order among them is unconstrained.
package eventbridge

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const targetPrefix = "AWSEvents."

// Handler serves EventBridge JSON-RPC requests against an EventBus driver.
type Handler struct {
	bus       ebdriver.EventBus
	accountID string
	region    string
}

// New returns an EventBridge handler backed by b. accountID and region are used
// to synthesize well-formed rule ARNs.
func New(b ebdriver.EventBus, accountID, region string) *Handler {
	return &Handler{bus: b, accountID: accountID, region: region}
}

// Matches returns true for EventBridge-shaped requests, identified by an
// X-Amz-Target header of "AWSEvents.<Operation>".
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// signingName is the SigV4 signing name of the service.
const signingName = "events"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches EventBridge operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	switch op {
	case "CreateEventBus":
		h.createEventBus(w, r)
	case "DescribeEventBus":
		h.describeEventBus(w, r)
	case "ListEventBuses":
		h.listEventBuses(w, r)
	case "DeleteEventBus":
		h.deleteEventBus(w, r)
	case "PutRule":
		h.putRule(w, r)
	case "DescribeRule":
		h.describeRule(w, r)
	case "ListRules":
		h.listRules(w, r)
	case "DeleteRule":
		h.deleteRule(w, r)
	case "EnableRule":
		h.enableRule(w, r)
	case "DisableRule":
		h.disableRule(w, r)
	case "PutTargets":
		h.putTargets(w, r)
	case "RemoveTargets":
		h.removeTargets(w, r)
	case "ListTargetsByRule":
		h.listTargetsByRule(w, r)
	case "ListRuleNamesByTarget":
		h.listRuleNamesByTarget(w, r)
	case "PutPermission":
		h.putPermission(w, r)
	case "RemovePermission":
		h.removePermission(w, r)
	case "PutEvents":
		h.putEvents(w, r)
	case "TestEventPattern":
		h.testEventPattern(w, r)
	case "TagResource":
		h.tagResource(w, r)
	case "UntagResource":
		h.untagResource(w, r)
	case "ListTagsForResource":
		h.listTagsForResource(w, r)
	default:
		h.serveExtendedOp(w, r, op)
	}
}

// serveExtendedOp serves the operations outside the main switch (archives,
// replays, connections, API destinations, global endpoints and partner event
// sources) and answers
// UnknownOperationException for anything else.
func (h *Handler) serveExtendedOp(w http.ResponseWriter, r *http.Request, op string) {
	if h.serveArchiveOp(w, r, op) || h.serveConnectionOp(w, r, op) || h.serveEndpointOp(w, r, op) ||
		h.servePartnerSourceOp(w, r, op) {
		return
	}

	awsjson.WriteError(w, http.StatusBadRequest,
		"UnknownOperationException", "unknown EventBridge operation: "+op)
}

// writeErr maps canonical cloudemu errors to EventBridge JSON error responses.
// EventBridge returns errors as HTTP 400 with a "__type" body the SDK maps to a
// typed exception.
func writeErr(w http.ResponseWriter, err error) {
	// Message strips the internal "<Code>: " prefix Error() prepends, so the wire
	// message carries only the human text. Real AWS never leaks a taxonomy name,
	// and the deliberately-verbatim DeleteRule wording must arrive intact.
	msg := cerrors.Message(err)

	switch {
	case errors.Is(err, ebdriver.ErrInvalidEventPattern):
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidEventPatternException", msg)
	case errors.Is(err, ebdriver.ErrIllegalStatus):
		awsjson.WriteError(w, http.StatusBadRequest, "IllegalStatusException", msg)
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceNotFoundException", msg)
	case cerrors.IsAlreadyExists(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceAlreadyExistsException", msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", msg)
	case cerrors.IsFailedPrecondition(err):
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidStateException", msg)
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		awsjson.WriteError(w, http.StatusBadRequest, "LimitExceededException", msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalException", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
