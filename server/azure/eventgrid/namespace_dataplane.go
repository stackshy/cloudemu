package eventgrid

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	egprov "github.com/stackshy/cloudemu/v2/providers/azure/eventgrid"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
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

// namespaceQueues is the namespace data-plane capability of the event bus
// backend (the Azure eventgrid.Mock implements it).
type namespaceQueues interface {
	NamespaceKeysByName(name string) (string, string, error)
	PublishToNamespaceTopic(ns, topic string, events []egprov.PublishedCloudEvent) error
	ReceiveFromNamespaceSubscription(ns, topic, name string, maxEvents int) ([]egprov.ReceivedEvent, error)
	SettleNamespaceEvents(ns, topic, name, action string, tokens []string, delay time.Duration) ([]string, []string, error)
}

// NamespaceDataPlaneHandler serves the Event Grid namespace data plane at
// https://{namespace}.{region}-1.eventgrid.azure.net: publish to a namespace
// topic and receive, acknowledge, release, reject or renew the lock on events
// of a queue subscription (api-version 2023-11-01 and later).
type NamespaceDataPlaneHandler struct {
	queues namespaceQueues
}

// NewNamespaceDataPlaneHandler returns the namespace data-plane handler, or nil
// when the backend has no namespace support.
func NewNamespaceDataPlaneHandler(b any) *NamespaceDataPlaneHandler {
	q, ok := b.(namespaceQueues)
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
		Service: providerName, DataPlane: scope.DataPlaneEventGrid,
		Match: server.Match{Hosts: hosts, Methods: []string{http.MethodPost}}, Owns: isNamespaceOp,
	}})
}

func (h *NamespaceDataPlaneHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ns := hostResource(r)
	op, _ := parseNamespaceOp(r.URL.Path)

	k1, k2, err := h.queues.NamespaceKeysByName(ns)
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "The namespace "+ns+" was not found."))
		return
	}

	if !publishAuthorized(r, []string{k1, k2}, time.Now()) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unauthenticated, azurearm.ReasonUnauthorized,
			"Request must contain one of the following authorization signature: Authorization: SharedAccessKey, "+
				"Authorization: SharedAccessSignature, or a Microsoft Entra bearer token."))

		return
	}

	switch op.action {
	case actionPublish:
		h.publish(w, r, ns, op.topic)
	case "receive":
		h.receive(w, r, ns, &op)
	case egprov.SettleAcknowledge, egprov.SettleRelease, egprov.SettleReject, egprov.SettleRenewLock:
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
	out := make([]egprov.PublishedCloudEvent, 0, len(events))

	for i := range events {
		out = append(out, egprov.PublishedCloudEvent{Raw: raws[i], Type: events[i].DetailType})
	}

	if err := h.queues.PublishToNamespaceTopic(ns, topic, out); err != nil {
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

	got, err := h.queues.ReceiveFromNamespaceSubscription(ns, op.topic, op.subscription, maxEvents)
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

	ok, failed, err := h.queues.SettleNamespaceEvents(ns, op.topic, op.subscription, op.action, body.LockTokens,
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
