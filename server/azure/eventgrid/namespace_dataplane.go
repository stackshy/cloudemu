package eventgrid

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	actionPublish = "publish"

	// topicOpSegments and subscriptionOpSegments are the path lengths of
	// /topics/{t}:publish and /topics/{t}/eventsubscriptions/{s}:{action}.
	topicOpSegments        = 2
	subscriptionOpSegments = 4

	defaultReceiveMaxEvents = 1
	maxReceiveEvents        = 100
)

// NamespaceDataPlaneHandler serves the Event Grid namespace data plane at
// https://{namespace}.{region}-1.eventgrid.azure.net: publish to a namespace
// topic and receive, acknowledge, release, reject or renew the lock on events
// of a queue subscription (api-version 2023-11-01 and later).
type NamespaceDataPlaneHandler struct {
	queues ebdriver.EventGridNamespaceQueues
}

// NewNamespaceDataPlaneHandler returns the namespace data-plane handler, or nil
// when the backend has no namespace support.
func NewNamespaceDataPlaneHandler(b any) *NamespaceDataPlaneHandler {
	q, ok := b.(ebdriver.EventGridNamespaceQueues)
	if !ok {
		return nil
	}

	return &NamespaceDataPlaneHandler{queues: q}
}

// namespaceOp is a parsed namespace data-plane path.
type namespaceOp struct {
	topic, subscription, action string
}

// parseNamespaceOp recognizes /topics/{t}:publish and
// /topics/{t}/eventsubscriptions/{s}:{action}.
func parseNamespaceOp(path string) (namespaceOp, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[0] != segTopics {
		return namespaceOp{}, false
	}

	last := parts[len(parts)-1]

	name, action, ok := strings.Cut(last, ":")
	if !ok {
		return namespaceOp{}, false
	}

	switch len(parts) {
	case topicOpSegments:
		return namespaceOp{topic: name, action: action}, action == actionPublish
	case subscriptionOpSegments:
		if !strings.EqualFold(parts[2], "eventsubscriptions") {
			return namespaceOp{}, false
		}

		return namespaceOp{topic: parts[1], subscription: name, action: action}, action != actionPublish
	}

	return namespaceOp{}, false
}

// isNamespaceOp reports whether r addresses a namespace topic or subscription
// operation.
func isNamespaceOp(r *http.Request) bool {
	_, ok := parseNamespaceOp(r.URL.Path)

	return ok
}

// Routes declares the namespace topic operations on an Event Grid host.
func (*NamespaceDataPlaneHandler) Routes() []server.Route {
	suffixes := HostSuffixes()

	hosts := make([]string, len(suffixes))
	for i, s := range suffixes {
		hosts[i] = "*" + s
	}

	return server.WithCodec(azurearm.DataPlane(azurearm.DataPlaneErrors()), []server.Route{{
		Service: providerName, DataPlane: scope.DataPlaneEventGrid, Auth: AuthScheme,
		Match: server.Match{Hosts: hosts, Methods: []string{http.MethodPost}}, Owns: isNamespaceOp,
	}})
}

// AccessKeys returns the access keys of namespace ns. checked is false when it
// does not exist.
func (h *NamespaceDataPlaneHandler) AccessKeys(ctx context.Context, ns string) (keys []string, checked bool, err error) {
	k, err := h.queues.NamespaceKeysByName(ctx, ns)
	if cerrors.IsNotFound(err) {
		return nil, false, nil
	}

	if err != nil {
		return nil, true, err
	}

	return []string{k.Key1, k.Key2}, true, nil
}

func (h *NamespaceDataPlaneHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ns := hostResource(r)
	op, _ := parseNamespaceOp(r.URL.Path)

	_, err := h.queues.NamespaceKeysByName(r.Context(), ns)
	if cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "The namespace "+ns+" was not found."))
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	switch op.action {
	case actionPublish:
		h.publish(w, r, ns, op.topic)
	case "receive":
		h.receive(w, r, ns, &op)
	case ebdriver.EventGridSettleAcknowledge, ebdriver.EventGridSettleRelease,
		ebdriver.EventGridSettleReject, ebdriver.EventGridSettleRenewLock:
		h.settle(w, r, ns, &op)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "unsupported operation "+op.action))
	}
}

func (h *NamespaceDataPlaneHandler) publish(w http.ResponseWriter, r *http.Request, ns, topic string) {
	body, ok := readPublishBody(w, r)
	if !ok {
		return
	}

	events, msg := decodeCloudEvents(body, topic)
	if msg != "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, msg))
		return
	}

	raws, _ := splitCloudEvents(body)
	out := make([]ebdriver.EventGridPublishedEvent, 0, len(events))

	for i := range events {
		out = append(out, ebdriver.EventGridPublishedEvent{Raw: raws[i], Type: events[i].DetailType})
	}

	if err := h.queues.PublishToNamespaceTopic(r.Context(), ns, topic, out); err != nil {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonNotFound))
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{})
}

// splitCloudEvents returns each CloudEvent of a single-event or batch body as
// raw JSON, in order.
func splitCloudEvents(body []byte) ([]json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "{") {
		return []json.RawMessage{json.RawMessage(trimmed)}, nil
	}

	var out []json.RawMessage
	err := json.Unmarshal([]byte(trimmed), &out)

	return out, err
}

type receiveDetail struct {
	BrokerProperties brokerProperties `json:"brokerProperties"`
	Event            json.RawMessage  `json:"event"`
}

type brokerProperties struct {
	LockToken     string `json:"lockToken"`
	DeliveryCount int    `json:"deliveryCount"`
}

func (h *NamespaceDataPlaneHandler) receive(w http.ResponseWriter, r *http.Request, ns string, op *namespaceOp) {
	maxEvents := defaultReceiveMaxEvents

	if v := r.URL.Query().Get("maxEvents"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxReceiveEvents {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, "maxEvents must be between 1 and 100."))
			return
		}

		maxEvents = n
	}

	got, err := h.queues.ReceiveFromNamespaceSubscription(r.Context(), ns, op.topic, op.subscription, maxEvents)
	if err != nil {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonNotFound))
		return
	}

	out := make([]receiveDetail, 0, len(got))
	for _, e := range got {
		out = append(out, receiveDetail{
			BrokerProperties: brokerProperties{LockToken: e.LockToken, DeliveryCount: e.DeliveryCount},
			Event:            e.Event,
		})
	}

	writeList(w, out)
}

type failedLockToken struct {
	LockToken string         `json:"lockToken"`
	Error     map[string]any `json:"error"`
}

func (h *NamespaceDataPlaneHandler) settle(w http.ResponseWriter, r *http.Request, ns string, op *namespaceOp) {
	var body struct {
		LockTokens []string `json:"lockTokens"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if len(body.LockTokens) == 0 {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest,
			"lockTokens must contain at least one token."))
		return
	}

	delaySeconds, _ := strconv.Atoi(r.URL.Query().Get("releaseDelayInSeconds"))

	ok, failed, err := h.queues.SettleNamespaceEvents(r.Context(), ns, op.topic, op.subscription, op.action, body.LockTokens,
		time.Duration(delaySeconds)*time.Second)
	if err != nil {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonNotFound))
		return
	}

	failedOut := make([]failedLockToken, 0, len(failed))
	for _, tok := range failed {
		failedOut = append(failedOut, failedLockToken{
			LockToken: tok,
			Error:     map[string]any{"code": "TokenLost", "message": "The lock on the event has expired or the token is invalid."},
		})
	}

	if ok == nil {
		ok = []string{}
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"succeededLockTokens": ok, "failedLockTokens": failedOut})
}
