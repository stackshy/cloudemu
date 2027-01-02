package servicebus

import (
	"cmp"
	"encoding/json"
	"encoding/xml"
	"io"
	"math"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	segMessages = "messages"
	// lockTokenParts is the [messageId, lockToken] tail of a locked-message URL.
	lockTokenParts = 2
	// subPathTail is the segment count of ".../subscriptions/{name}/messages",
	// counted from the message segment back to the "subscriptions" keyword.
	subPathTail = 2
	// dlqSuffix is the reserved sub-queue segment addressing an entity's
	// dead-letter queue (received from <entity>/$DeadLetterQueue/messages).
	dlqSuffix = "$DeadLetterQueue"
)

// isDLQSegment reports whether seg is the dead-letter sub-queue address suffix,
// matched case-insensitively ($DeadLetterQueue / $deadletterqueue).
func isDLQSegment(seg string) bool { return strings.EqualFold(seg, dlqSuffix) }

// isDataPlanePath reports whether p is a raw-HTTP Service Bus data-plane URL
// (containing a complete /messages segment) rather than an ARM control-plane path.
func isDataPlanePath(p string) bool {
	if strings.HasPrefix(p, "/subscriptions/") {
		return false
	}

	tgt, ok := parseDataPlanePath(p)

	return ok && tgt.entity != ""
}

// dataPlaneTarget is a parsed data-plane URL. entity is a queue name, or a
// topic name when sub is non-empty (topic-subscription addressing).
type dataPlaneTarget struct {
	namespace string
	entity    string
	sub       string   // subscription name; "" for a queue or a topic send
	dlq       bool     // .../$DeadLetterQueue/messages addressing
	head      bool     // .../messages/head
	lock      []string // [messageId, lockToken] for .../messages/{id}/{token}
	// hostScoped reports that the namespace came from a
	// {namespace}.servicebus.windows.net host rather than the path.
	hostScoped bool
}

// messagesBase returns the "/messages" URL prefix for building the Location
// header of a peek-locked message, honoring topic-subscription and dead-letter
// sub-queue addressing.
func (t *dataPlaneTarget) messagesBase() string {
	base := "/" + t.entity
	if t.namespace != "" && !t.hostScoped {
		base = "/" + t.namespace + base
	}

	if t.sub != "" {
		base += "/" + segSubs + "/" + t.sub
	}

	if t.dlq {
		base += "/" + dlqSuffix
	}

	return base + "/" + segMessages
}

func parseDataPlanePath(p string) (dataPlaneTarget, bool) {
	return parseDataPlanePathMode(p, false)
}

func parseHostDataPlanePath(p string) (dataPlaneTarget, bool) {
	return parseDataPlanePathMode(p, true)
}

func parseDataPlanePathMode(p string, hostScoped bool) (dataPlaneTarget, bool) {
	segs := strings.Split(strings.Trim(p, "/"), "/")

	mi := -1

	for i, s := range segs {
		if s == segMessages {
			mi = i
			break
		}
	}

	if mi < 1 {
		return dataPlaneTarget{}, false
	}

	var tgt dataPlaneTarget
	if hostScoped {
		tgt = parseHostEntityScope(segs, mi)
	} else {
		tgt = parseEntityScope(segs, mi)
	}

	switch after := segs[mi+1:]; {
	case len(after) == 0:
	case len(after) == 1 && after[0] == "head":
		tgt.head = true
	case len(after) >= lockTokenParts:
		// A MessageId may itself contain slashes; the lock token is always last.
		last := len(after) - 1
		tgt.lock = []string{strings.Join(after[:last], "/"), after[last]}
	default:
		return dataPlaneTarget{}, false
	}

	return tgt, true
}

// parseEntityScope resolves namespace/entity/subscription from the segments
// that precede the /messages segment at index mi. A ".../{topic}/subscriptions/
// {sub}/messages" shape addresses a topic subscription; anything else is a flat
// queue (or a topic send). A trailing "$DeadLetterQueue" segment before
// /messages is stripped into the dlq flag, leaving the entity address behind it.
func parseEntityScope(segs []string, mi int) dataPlaneTarget {
	// end is the virtual /messages index once a $DeadLetterQueue suffix, if any,
	// is peeled off the entity address.
	end := mi

	dlq := mi >= 1 && isDLQSegment(segs[mi-1])
	if dlq {
		end = mi - 1
	}

	// A bare "$DeadLetterQueue/messages" leaves no entity segment; report it as
	// empty so serveDataPlane rejects the path.
	if end < 1 {
		return dataPlaneTarget{dlq: dlq}
	}

	var tgt dataPlaneTarget

	switch {
	case end > subPathTail && strings.EqualFold(segs[end-subPathTail], segSubs):
		tgt = dataPlaneTarget{entity: segs[end-subPathTail-1], sub: segs[end-1]}
		// The namespace is absent from the path when the host names it.
		if end > subPathTail+1 {
			tgt.namespace = segs[end-subPathTail-2]
		}
	default:
		tgt = dataPlaneTarget{entity: segs[end-1]}
		if end >= lockTokenParts {
			tgt.namespace = segs[end-lockTokenParts]
		}
	}

	tgt.dlq = dlq

	return tgt
}

func parseHostEntityScope(segs []string, mi int) dataPlaneTarget {
	end := mi
	dlq := mi >= 1 && isDLQSegment(segs[mi-1])

	if dlq {
		end = mi - 1
	}

	if end < 1 {
		return dataPlaneTarget{hostScoped: true, dlq: dlq}
	}

	if end > subPathTail && strings.EqualFold(segs[end-subPathTail], segSubs) {
		return dataPlaneTarget{
			hostScoped: true,
			entity:     strings.Join(segs[:end-subPathTail], "/"),
			sub:        segs[end-1],
			dlq:        dlq,
		}
	}

	return dataPlaneTarget{
		hostScoped: true,
		entity:     strings.Join(segs[:end], "/"),
		dlq:        dlq,
	}
}

func (h *Handler) serveDataPlane(w http.ResponseWriter, r *http.Request) {
	if req, _ := scope.FromContext(r.Context()); req.DataPlane.Key != "" {
		h.serveHostDataPlane(w, r, req.DataPlane.Key)
		return
	}

	tgt, ok := parseDataPlanePath(r.URL.Path)
	if !ok || tgt.entity == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed data-plane path"))
		return
	}

	h.dispatchDataPlaneTarget(w, r, &tgt)
}

func (h *Handler) serveHostDataPlane(w http.ResponseWriter, r *http.Request, hostNS string) {
	tgt, ok := parseHostDataPlanePath(r.URL.Path)
	if !ok || tgt.entity == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed data-plane path"))
		return
	}

	tgt.namespace = hostNS
	h.dispatchDataPlaneTarget(w, r, &tgt)
}

func (h *Handler) dispatchDataPlaneTarget(w http.ResponseWriter, r *http.Request, tgt *dataPlaneTarget) {
	if tgt.sub != "" {
		h.serveSubscriptionData(w, r, tgt)
		return
	}

	h.serveEntityData(w, r, tgt)
}

// serveEntityData routes a flat "/{entity}/messages" request. The entity is a
// queue when it exists as one; otherwise a topic (send fans out to every
// subscription). Receiving directly from a topic is not permitted.
func (h *Handler) serveEntityData(w http.ResponseWriter, r *http.Request, tgt *dataPlaneTarget) {
	if q, ok := h.sb.ResolveQueue(tgt.namespace, tgt.entity); ok {
		h.routeQueueOps(w, r, &q, tgt)
		return
	}

	maxKB, ok := h.sb.ResolveTopic(tgt.namespace, tgt.entity)
	if !ok {
		writeEntityNotFound(w, tgt, tgt.entity)
		return
	}

	if tgt.head || len(tgt.lock) == lockTokenParts {
		azurearm.WriteCErr(w, h.sb.CheckTopicReceive())
		return
	}

	h.dataPlaneTopicSend(w, r, tgt, httpMessageLimit(maxKB))
}

// serveSubscriptionData routes a "/{topic}/subscriptions/{sub}/messages"
// request. Only receive/peek-lock/complete/abandon/renew-lock (and the same on
// the $DeadLetterQueue sub-queue) are valid; sending is done against the parent
// topic.
func (h *Handler) serveSubscriptionData(w http.ResponseWriter, r *http.Request, tgt *dataPlaneTarget) {
	ep, ok := h.sb.ResolveSubscription(tgt.namespace, tgt.entity, tgt.sub)
	if !ok {
		writeEntityNotFound(w, tgt, tgt.entity+"/"+segSubs+"/"+tgt.sub)
		return
	}

	if tgt.dlq {
		h.serveDeadLetter(w, r, ep.DeadLetterURL, ep.LockSeconds, tgt)
		return
	}

	switch {
	case len(tgt.lock) == lockTokenParts:
		h.serveLockedMessage(w, r, ep.URL, tgt.lock[1], ep.LockSeconds)
	case tgt.head:
		h.serveHead(w, r, ep.URL, tgt)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInvalidOperation,
			"cannot send to a subscription; send to the parent topic"))
	}
}

// routeQueueOps dispatches the queue send/receive/complete/abandon/renew-lock
// verbs, routing $DeadLetterQueue-addressed requests to the DLQ store.
func (h *Handler) routeQueueOps(w http.ResponseWriter, r *http.Request, ep *mqdriver.AzureEntityEndpoint, tgt *dataPlaneTarget) {
	if tgt.dlq {
		h.serveDeadLetter(w, r, ep.DeadLetterURL, ep.LockSeconds, tgt)
		return
	}

	switch {
	case len(tgt.lock) == lockTokenParts:
		h.serveLockedMessage(w, r, ep.URL, tgt.lock[1], ep.LockSeconds)
	case tgt.head:
		h.serveHead(w, r, ep.URL, tgt)
	default:
		h.dataPlaneSend(w, r, ep)
	}
}

// serveDeadLetter handles receive/complete/abandon/renew-lock against an
// entity's dead-letter sub-queue. Sending to the DLQ is rejected.
func (h *Handler) serveDeadLetter(w http.ResponseWriter, r *http.Request, dlqURL string, lockSecs int, tgt *dataPlaneTarget) {
	switch {
	case len(tgt.lock) == lockTokenParts:
		h.serveLockedMessage(w, r, dlqURL, tgt.lock[1], lockSecs)
	case tgt.head:
		h.serveHead(w, r, dlqURL, tgt)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInvalidOperation,
			"cannot send to the dead-letter sub-queue"))
	}
}

// httpMessageLimit is the largest message body in bytes an entity accepts over
// HTTP: its configured maximum, capped at 1 MB because larger messages need
// AMQP.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-quotas
func httpMessageLimit(kb int64) int64 {
	return min(kb, maxHTTPMessageKB) * bytesPerKB
}

const (
	maxHTTPMessageKB = 1024
	bytesPerKB       = 1024
)

func (h *Handler) serveHead(w http.ResponseWriter, r *http.Request, url string, tgt *dataPlaneTarget) {
	switch r.Method {
	case http.MethodDelete:
		h.dataPlaneReceiveDelete(w, r, url)
	case http.MethodPost:
		h.dataPlanePeekLock(w, r, url, tgt)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed,
			"messages/head accepts DELETE (receive-and-delete) or POST (peek-lock)"))
	}
}

// serveLockedMessage handles complete (DELETE), abandon (PUT) and renew-lock
// (POST) on a locked message addressed by .../messages/{messageId}/{lockToken}.
// Renew re-arms the visibility window by the entity's configured lock duration.
func (h *Handler) serveLockedMessage(w http.ResponseWriter, r *http.Request, url, lockToken string, lockSecs int) {
	switch r.Method {
	case http.MethodDelete:
		if err := h.sb.DeleteMessage(r.Context(), url, lockToken); err != nil {
			writeLockError(w, err)
			return
		}

		writeEmpty(w, http.StatusOK)
	case http.MethodPut:
		if err := h.sb.ChangeVisibility(r.Context(), url, lockToken, 0); err != nil {
			writeLockError(w, err)
			return
		}

		writeEmpty(w, http.StatusOK)
	case http.MethodPost:
		if err := h.sb.ChangeVisibility(r.Context(), url, lockToken, lockSecs); err != nil {
			writeLockError(w, err)
			return
		}

		writeEmpty(w, http.StatusOK)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed,
			"locked message accepts DELETE (complete), PUT (abandon) or POST (renew-lock)"))
	}
}

func (h *Handler) dataPlaneSend(w http.ResponseWriter, r *http.Request, ep *mqdriver.AzureEntityEndpoint) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "send requires POST"))
		return
	}

	body, ok := readMessageBody(w, r, httpMessageLimit(ep.MaxMessageSizeKB))
	if !ok {
		return
	}

	bp := parseWireBrokerProps(r)
	in := bp.sendInput(ep.URL, body, ep.TTLSeconds)
	in.Attributes = customHeaderProps(r)

	if _, err := h.sb.SendMessage(r.Context(), in); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeEmpty(w, http.StatusCreated)
}

// dataPlaneTopicSend publishes a message to a topic. A topic with no
// subscriptions, or with none whose rules match, still returns 201 (the message
// is accepted and dropped), matching Azure.
func (h *Handler) dataPlaneTopicSend(w http.ResponseWriter, r *http.Request, tgt *dataPlaneTarget, maxBytes int64) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "send requires POST"))
		return
	}

	body, ok := readMessageBody(w, r, maxBytes)
	if !ok {
		return
	}

	bp := parseWireBrokerProps(r)
	in := bp.sendInput("", body, 0)
	in.Attributes = customHeaderProps(r)

	if err := h.sb.PublishToTopic(r.Context(), tgt.namespace, tgt.entity, &in); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeEmpty(w, http.StatusCreated)
}

// wireBrokerProps is the sender-supplied BrokerProperties header of the Service
// Bus REST "Send Message" API: brokered-message system properties plus the
// TimeToLive and ScheduledEnqueueTimeUtc that control expiry and scheduling.
// https://learn.microsoft.com/rest/api/servicebus/send-message-to-queue
type wireBrokerProps struct {
	MessageID               string  `json:"MessageId,omitempty"`
	CorrelationID           string  `json:"CorrelationId,omitempty"`
	SessionID               string  `json:"SessionId,omitempty"`
	Label                   string  `json:"Label,omitempty"`
	ReplyTo                 string  `json:"ReplyTo,omitempty"`
	To                      string  `json:"To,omitempty"`
	ReplyToSessionID        string  `json:"ReplyToSessionId,omitempty"`
	ContentType             string  `json:"ContentType,omitempty"`
	TimeToLive              float64 `json:"TimeToLive,omitempty"`
	PartitionKey            string  `json:"PartitionKey,omitempty"`
	ScheduledEnqueueTimeUtc string  `json:"ScheduledEnqueueTimeUtc,omitempty"`
}

// parseWireBrokerProps reads the sender-supplied BrokerProperties header off a
// data-plane send request. A missing or malformed header yields the zero value.
func parseWireBrokerProps(r *http.Request) wireBrokerProps {
	var bp wireBrokerProps

	if h := r.Header.Get("BrokerProperties"); h != "" {
		_ = json.Unmarshal([]byte(h), &bp)
	}

	// The message's content type travels in the HTTP Content-Type header.
	if bp.ContentType == "" {
		bp.ContentType = r.Header.Get("Content-Type")
	}

	return bp
}

func isQuoted(v string) bool {
	return len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"'
}

// customHeaderProps extracts the sender's custom application properties from a
// data-plane send request. Per the Service Bus REST protocol, user properties
// travel as individual HTTP headers alongside the system-property
// BrokerProperties header; reserved protocol headers and the literal value
// "null" are dropped. https://learn.microsoft.com/rest/api/servicebus/send-message-to-queue
func customHeaderProps(r *http.Request) map[string]string {
	out := map[string]string{}

	for name, vals := range r.Header {
		if len(vals) == 0 || isReservedHeader(name) {
			continue
		}

		v := vals[0]
		if v == "" || strings.EqualFold(v, "null") {
			continue
		}

		out[name] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// isReservedHeader reports whether a header name is a Service Bus protocol
// header or a standard HTTP header that must not be surfaced as a custom
// application property. Matched case-insensitively.
func isReservedHeader(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "x-ms-") || strings.HasPrefix(lower, "sec-") {
		return true
	}

	switch lower {
	case "authorization", "content-type", "content-length", "content-encoding",
		"content-md5", "brokerproperties", "x-ms-retrypolicy", "host", "user-agent",
		"accept", "accept-encoding", "accept-charset", "accept-language", "connection",
		"date", "expect", "transfer-encoding", "cookie", "cache-control", "pragma",
		"referer", "origin", "range", "te", "trailer", "upgrade", "via", "warning",
		"keep-alive", "server", "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto",
		"traceparent", "tracestate", "request-id", "proxy-authorization", "proxy-connection":
		return true
	default:
		return false
	}
}

// systemProperties returns the non-empty brokered-message system properties to
// persist and echo back to the receiver, or nil when none were supplied.
func (b *wireBrokerProps) systemProperties() map[string]string {
	m := map[string]string{}

	if at := parseScheduledEnqueueTime(b.ScheduledEnqueueTimeUtc); !at.IsZero() {
		m["ScheduledEnqueueTimeUtc"] = httpDate(at)
	}

	for k, v := range map[string]string{
		"MessageId":        b.MessageID,
		"CorrelationId":    b.CorrelationID,
		"SessionId":        b.SessionID,
		"Label":            b.Label,
		"ReplyTo":          b.ReplyTo,
		"To":               b.To,
		"ReplyToSessionId": b.ReplyToSessionID,
		"ContentType":      b.ContentType,
		"PartitionKey":     b.PartitionKey,
	} {
		if v != "" {
			m[k] = v
		}
	}

	if len(m) == 0 {
		return nil
	}

	return m
}

// sendInput builds the driver send input for a message: it persists the
// sender's system properties, resolves the effective TTL (the shorter of the
// message's TimeToLive and the entity default, which is also a ceiling:
// https://learn.microsoft.com/azure/service-bus-messaging/message-expiration),
// and converts ScheduledEnqueueTimeUtc
// into a delivery delay.
func (b *wireBrokerProps) sendInput(url, body string, defaultTTLSecs int) mqdriver.SendMessageInput {
	in := mqdriver.SendMessageInput{
		QueueURL:         url,
		Body:             body,
		SystemProperties: b.systemProperties(),
	}

	if ttl := mqdriver.ShorterTTL(b.ttlSeconds(), defaultTTLSecs); ttl > 0 {
		in.MessageTTLSeconds = &ttl
	}

	in.ScheduledEnqueueTime = parseScheduledEnqueueTime(b.ScheduledEnqueueTimeUtc)

	return in
}

// ttlSeconds is the message's TimeToLive in whole seconds, rounded up, or 0 for
// none. TimeSpan.MaxValue, which a receive reports for a message that never
// expires, is longer than a Duration holds and also means none.
func (b *wireBrokerProps) ttlSeconds() int {
	if b.TimeToLive <= 0 || b.TimeToLive >= float64(maxDurationSeconds) {
		return 0
	}

	return int(math.Ceil(b.TimeToLive))
}

// maxDurationSeconds is the longest time.Duration in whole seconds. A longer TTL
// never runs out.
const maxDurationSeconds = int(math.MaxInt64 / time.Second)

// parseScheduledEnqueueTime reads ScheduledEnqueueTimeUtc. The Service Bus REST
// docs use the RFC 1123 form ("Sun, 06 Nov 1994 08:49:37 GMT"); ISO 8601 is
// accepted too. An empty or unparseable value means no schedule.
func parseScheduledEnqueueTime(raw string) time.Time {
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC3339Nano, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}

	return time.Time{}
}

// readSendBody reads a size-capped request body, writing an error on failure.
func readSendBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonPayloadTooLarge, err.Error()))
		return "", false
	}

	return string(body), true
}

// readMessageBody reads a sent message, answering the documented 403 when it is
// larger than the entity accepts.
func readMessageBody(w http.ResponseWriter, r *http.Request, limit int64) (string, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeDataPlaneError(w, http.StatusBadRequest, "The request body could not be read.")
		return "", false
	}

	if int64(len(body)) > limit {
		tooLarge := cerrors.New(cerrors.PermissionDenied,
			"The message size exceeds the maximum of "+strconv.FormatInt(limit, 10)+" bytes the entity accepts.")
		writeDataPlaneError(w, azurearm.DataPlaneErrors().Resolve(tooLarge).Status, cerrors.Message(tooLarge))

		return "", false
	}

	return string(body), true
}

// writeEmpty sends the empty application/xml reply of a successful send,
// complete, abandon or renew.
func writeEmpty(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", xmlContentType)
	w.WriteHeader(status)
}

const xmlContentType = "application/xml; charset=utf-8"

func (h *Handler) dataPlaneReceiveDelete(w http.ResponseWriter, r *http.Request, url string) {
	msgs, err := h.sb.ReceiveMessages(r.Context(), mqdriver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if len(msgs) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if err := h.sb.DeleteMessage(r.Context(), url, msgs[0].ReceiptHandle); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeMessage(w, &msgs[0], http.StatusOK)
}

func (h *Handler) dataPlanePeekLock(w http.ResponseWriter, r *http.Request, url string, tgt *dataPlaneTarget) {
	msgs, err := h.sb.ReceiveMessages(r.Context(), mqdriver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if len(msgs) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	msg := msgs[0]
	w.Header().Set("Location", requestBaseURL(r)+tgt.messagesBase()+lockedMessagePath(&msg))
	w.Header().Set("Brokerproperties", brokerPropertiesHeader(&msg, true))
	writeMessage(w, &msg, http.StatusCreated)
}

// lockedMessagePath is the "/{messageId|sequenceNumber}/{lockToken}" tail of the
// absolute Location URI of a peek-locked message, which clients use unchanged to
// complete, abandon or renew the lock. The sequence number stands in when the
// sender set no MessageId.
// https://learn.microsoft.com/rest/api/servicebus/peek-lock-message-non-destructive-read
func lockedMessagePath(msg *mqdriver.Message) string {
	ref := msg.SystemProperties["MessageId"]
	if ref == "" {
		ref = cmp.Or(msg.SequenceNumber, msg.MessageID)
	}

	return "/" + neturl.PathEscape(ref) + "/" + msg.ReceiptHandle
}

// requestBaseURL is the scheme and host the request came in on.
func requestBaseURL(r *http.Request) string {
	return requestScheme(r) + "://" + r.Host
}

// requestScheme is the scheme the request came in on.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}

// effectiveMessageID is the MessageId a receiver sees: the sender's when it
// set one, else the broker-assigned id.
func effectiveMessageID(msg *mqdriver.Message) string {
	if id := msg.SystemProperties["MessageId"]; id != "" {
		return id
	}

	return msg.MessageID
}

// maxTimeToLiveSeconds is TimeSpan.MaxValue in seconds, the TimeToLive Service
// Bus reports for a message on an entity with no default message TTL.
const maxTimeToLiveSeconds = 922337203685.4775807

// brokerPropertiesHeader builds the BrokerProperties response header from a
// received message: the sender's preserved system properties, the effective
// MessageId, the broker-assigned DeliveryCount, SequenceNumber,
// EnqueuedTimeUtc, State and TimeToLive, and for a peek-locked message the
// LockToken and LockedUntilUtc. Dates use the HTTP date format.
// https://learn.microsoft.com/rest/api/servicebus/peek-lock-message-non-destructive-read
func brokerPropertiesHeader(msg *mqdriver.Message, locked bool) string {
	props := make(map[string]any, len(msg.SystemProperties)+brokerPropsExtra)
	for k, v := range msg.SystemProperties {
		// The content type goes back in the Content-Type header.
		if k != "ContentType" {
			props[k] = v
		}
	}

	props["MessageId"] = effectiveMessageID(msg)
	props["DeliveryCount"] = msg.ReceiveCount
	props["State"] = statusActive
	props["TimeToLive"] = timeToLiveSeconds(msg)

	if n, err := strconv.ParseInt(msg.SequenceNumber, 10, 64); err == nil {
		props["SequenceNumber"] = n
	}

	if !msg.EnqueuedAt.IsZero() {
		props["EnqueuedTimeUtc"] = httpDate(msg.EnqueuedAt)
	}

	if locked {
		props["LockToken"] = msg.ReceiptHandle

		if !msg.LockedUntil.IsZero() {
			props["LockedUntilUtc"] = httpDate(msg.LockedUntil)
		}
	}

	b, _ := json.Marshal(props)

	return string(b)
}

// brokerPropsExtra is the number of broker-assigned properties added to the
// sender's system properties.
const brokerPropsExtra = 8

// timeToLiveSeconds is the message's TimeToLive in seconds: from its enqueue
// time to its expiry, or TimeSpan.MaxValue when it never expires.
func timeToLiveSeconds(msg *mqdriver.Message) float64 {
	if msg.ExpiresAt.IsZero() || msg.EnqueuedAt.IsZero() {
		return maxTimeToLiveSeconds
	}

	return msg.ExpiresAt.Sub(msg.EnqueuedAt).Seconds()
}

// httpDate renders t in the HTTP date format the Service Bus REST plane uses.
func httpDate(t time.Time) string { return t.UTC().Format(http.TimeFormat) }

func writeMessage(w http.ResponseWriter, msg *mqdriver.Message, status int) {
	if h := w.Header().Get("Brokerproperties"); h == "" {
		w.Header().Set("Brokerproperties", brokerPropertiesHeader(msg, false))
	}

	writeCustomProperties(w.Header(), msg.Attributes)
	w.Header().Set("Content-Type", mqdriver.AzureContentType(msg))
	w.WriteHeader(status)
	_, _ = w.Write([]byte(msg.Body))
}

// writeCustomProperties echoes the message's application properties as one
// header each. A string value is sent double-quoted, as Service Bus does; a
// value that was already quoted, or reads as a bool or a number, goes out as is.
func writeCustomProperties(h http.Header, attrs map[string]string) {
	for k, v := range attrs {
		h.Set(k, customHeaderValue(v))
	}
}

func customHeaderValue(v string) string {
	if isQuoted(v) {
		return v
	}

	if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return v
	}

	if b, err := strconv.ParseBool(v); err == nil && strconv.FormatBool(b) == v {
		return v
	}

	return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
}

// writeEntityNotFound answers a data-plane request for a queue, topic or
// subscription that does not exist with an XML Error body naming the sb://
// entity address. The status is 404 for a send and 410 for the receive, peek-lock
// and lock operations, where 404 means a lost lock.
// https://learn.microsoft.com/rest/api/servicebus/send-message-to-queue
// https://learn.microsoft.com/rest/api/servicebus/delete-message
func writeEntityNotFound(w http.ResponseWriter, tgt *dataPlaneTarget, entity string) {
	status := http.StatusNotFound
	if tgt.head || len(tgt.lock) > 0 {
		status = http.StatusGone
	}

	detail := "The messaging entity 'sb://" + strings.ToLower(tgt.namespace) + sbHost + "/" + strings.ToLower(entity) +
		"' could not be found. To know more visit https://aka.ms/sbResourceMgrExceptions."

	writeDataPlaneError(w, status, detail)
}

// writeDataPlaneError writes the XML Error body of the Service Bus REST plane.
func writeDataPlaneError(w http.ResponseWriter, status int, detail string) {
	var buf strings.Builder

	buf.WriteString("<Error><Code>" + strconv.Itoa(status) + "</Code><Detail>")
	_ = xml.EscapeText(&buf, []byte(detail))
	buf.WriteString("</Detail></Error>")

	w.Header().Set("Content-Type", xmlContentType)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(buf.String()))
}

func writeLockError(w http.ResponseWriter, err error) {
	if cerrors.IsNotFound(err) {
		// https://learn.microsoft.com/rest/api/servicebus/delete-message
		writeDataPlaneError(w, http.StatusNotFound, "The lock supplied is invalid. Either the lock expired, "+
			"or the message has already been removed from the queue.")

		return
	}

	azurearm.WriteCErr(w, err)
}
