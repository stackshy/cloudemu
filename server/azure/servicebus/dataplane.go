package servicebus

import (
	"cmp"
	"context"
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
// (contains a /messages segment) rather than an ARM control-plane path.
func isDataPlanePath(p string) bool {
	if strings.HasPrefix(p, "/subscriptions/") {
		return false
	}

	return strings.Contains(p, "/"+segMessages)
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

	tgt := parseEntityScope(segs, mi)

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

func (h *Handler) serveDataPlane(w http.ResponseWriter, r *http.Request) {
	tgt, ok := parseDataPlanePath(r.URL.Path)
	if !ok || tgt.entity == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed data-plane path")
		return
	}

	if tgt.namespace == "" {
		tgt.namespace = hostNamespace(r.Host)
		tgt.hostScoped = tgt.namespace != ""
	}

	if tgt.sub != "" {
		h.serveSubscriptionData(w, r, &tgt)
		return
	}

	h.serveEntityData(w, r, &tgt)
}

// serveEntityData routes a flat "/{entity}/messages" request. The entity is a
// queue when it exists as one; otherwise a topic (send fans out to every
// subscription). Receiving directly from a topic is not permitted.
func (h *Handler) serveEntityData(w http.ResponseWriter, r *http.Request, tgt *dataPlaneTarget) {
	if cfg, ok := h.resolveQueue(tgt.namespace, tgt.entity); ok {
		h.routeQueueOps(w, r, &cfg, tgt)
		return
	}

	targets, limit, ok := h.resolveTopicSubURLs(tgt.namespace, tgt.entity)
	if !ok {
		writeEntityNotFound(w, tgt, tgt.entity)
		return
	}

	if tgt.head || len(tgt.lock) == lockTokenParts {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidOperation",
			"cannot receive directly from a topic; address a topic subscription")

		return
	}

	h.dataPlaneTopicSend(w, r, targets, limit)
}

// serveSubscriptionData routes a "/{topic}/subscriptions/{sub}/messages"
// request. Only receive/peek-lock/complete/abandon/renew-lock (and the same on
// the $DeadLetterQueue sub-queue) are valid; sending is done against the parent
// topic.
func (h *Handler) serveSubscriptionData(w http.ResponseWriter, r *http.Request, tgt *dataPlaneTarget) {
	cfg, ok := h.resolveSubscription(tgt.namespace, tgt.entity, tgt.sub)
	if !ok {
		writeEntityNotFound(w, tgt, tgt.entity+"/"+segSubs+"/"+tgt.sub)
		return
	}

	if tgt.dlq {
		h.serveDeadLetter(w, r, cfg.dlqURL, cfg.lockSecs, tgt)
		return
	}

	switch {
	case len(tgt.lock) == lockTokenParts:
		h.serveLockedMessage(w, r, cfg.url, tgt.lock[1], cfg.lockSecs)
	case tgt.head:
		h.serveHead(w, r, cfg.url, tgt)
	default:
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidOperation",
			"cannot send to a subscription; send to the parent topic")
	}
}

// routeQueueOps dispatches the queue send/receive/complete/abandon/renew-lock
// verbs, routing $DeadLetterQueue-addressed requests to the DLQ store.
func (h *Handler) routeQueueOps(w http.ResponseWriter, r *http.Request, cfg *queueDataPlane, tgt *dataPlaneTarget) {
	if tgt.dlq {
		h.serveDeadLetter(w, r, cfg.dlqURL, cfg.lockSecs, tgt)
		return
	}

	switch {
	case len(tgt.lock) == lockTokenParts:
		h.serveLockedMessage(w, r, cfg.url, tgt.lock[1], cfg.lockSecs)
	case tgt.head:
		h.serveHead(w, r, cfg.url, tgt)
	default:
		h.dataPlaneSend(w, r, cfg)
	}
}

// serveDeadLetter handles receive/complete/abandon/renew-lock against an
// entity's dead-letter sub-queue. Sending to the DLQ is rejected.
func (h *Handler) serveDeadLetter(w http.ResponseWriter, r *http.Request, dlqURL string, lockSecs int, tgt *dataPlaneTarget) {
	if dlqURL == "" {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "dead-letter queue not found")
		return
	}

	switch {
	case len(tgt.lock) == lockTokenParts:
		h.serveLockedMessage(w, r, dlqURL, tgt.lock[1], lockSecs)
	case tgt.head:
		h.serveHead(w, r, dlqURL, tgt)
	default:
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidOperation",
			"cannot send to the dead-letter sub-queue")
	}
}

// dataNamespaces returns the namespace(s) to search for a data-plane entity.
// With an explicit namespace it returns just that one (case-insensitively) when
// present; without one, it returns every namespace so a bare entity name still
// resolves. Callers must hold h.mu.
func (h *Handler) dataNamespaces(namespace string) []*namespaceState {
	if namespace != "" {
		if ns, ok := h.namespaces.Get(nsKey(namespace)); ok {
			return []*namespaceState{ns}
		}

		return nil
	}

	return h.namespaces.SortedValues()
}

// queueDataPlane is a queue's resolved data-plane configuration: its backing
// store URL, its paired dead-letter store URL, the default message TTL applied
// to sends, and the peek-lock duration used for locks/renew-lock.
type queueDataPlane struct {
	url      string
	dlqURL   string
	ttlSecs  int
	lockSecs int
	maxBytes int64
}

// resolveQueue resolves a namespace/queue pair's data-plane configuration.
func (h *Handler) resolveQueue(namespace, queue string) (queueDataPlane, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for _, ns := range h.dataNamespaces(namespace) {
		if rec, ok := ns.Queues[queue]; ok {
			return queueDataPlane{
				url:      rec.DriverURL,
				dlqURL:   rec.DLQURL,
				ttlSecs:  ttlSecondsFromISO(rec.Props.DefaultMessageTimeToLive),
				lockSecs: lockDurationSeconds(rec.Props.LockDuration),
				maxBytes: httpMessageLimit(rec.Props.MaxMessageSizeInKilobytes),
			}, true
		}
	}

	return queueDataPlane{}, false
}

// subDataPlane is a subscription's resolved data-plane configuration.
type subDataPlane struct {
	url      string
	dlqURL   string
	lockSecs int
}

// resolveSubscription resolves a topic subscription's data-plane configuration.
func (h *Handler) resolveSubscription(namespace, topic, sub string) (subDataPlane, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for _, ns := range h.dataNamespaces(namespace) {
		t, ok := ns.Topics[topic]
		if !ok {
			continue
		}

		s, ok := t.Subs[sub]
		if !ok {
			return subDataPlane{}, false
		}

		return subDataPlane{
			url:      s.DriverURL,
			dlqURL:   s.DLQURL,
			lockSecs: lockDurationSeconds(s.Props.LockDuration),
		}, true
	}

	return subDataPlane{}, false
}

// topicSubTarget is one subscription fan-out target: its backing queue URL, its
// default message TTL, plus a snapshot of its rules' filter properties,
// evaluated against each published message to decide whether that subscription
// receives it.
type topicSubTarget struct {
	url     string
	ttlSecs int
	rules   []ruleProperties
}

// resolveTopicSubURLs returns the fan-out targets of every subscription on a
// topic, the largest message body the topic accepts, and whether it exists.
func (h *Handler) resolveTopicSubURLs(namespace, topic string) (targets []topicSubTarget, maxBytes int64, ok bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for _, ns := range h.dataNamespaces(namespace) {
		t, ok := ns.Topics[topic]
		if !ok {
			continue
		}

		targets = make([]topicSubTarget, 0, len(t.Subs))

		for _, n := range sortedKeys(t.Subs) {
			sub := t.Subs[n]

			rules := make([]ruleProperties, 0, len(sub.Rules))
			for _, rn := range sortedKeys(sub.Rules) {
				rules = append(rules, sub.Rules[rn].Props)
			}

			targets = append(targets, topicSubTarget{
				url: sub.DriverURL,
				ttlSecs: shorterTTL(ttlSecondsFromISO(t.Props.DefaultMessageTimeToLive),
					ttlSecondsFromISO(sub.Props.DefaultMessageTimeToLive)),
				rules: rules,
			})
		}

		return targets, httpMessageLimit(t.Props.MaxMessageSizeInKilobytes), true
	}

	return nil, 0, false
}

func (h *Handler) serveHead(w http.ResponseWriter, r *http.Request, url string, tgt *dataPlaneTarget) {
	switch r.Method {
	case http.MethodDelete:
		h.dataPlaneReceiveDelete(w, r, url)
	case http.MethodPost:
		h.dataPlanePeekLock(w, r, url, tgt)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
			"messages/head accepts DELETE (receive-and-delete) or POST (peek-lock)")
	}
}

// serveLockedMessage handles complete (DELETE), abandon (PUT) and renew-lock
// (POST) on a locked message addressed by .../messages/{messageId}/{lockToken}.
// Renew re-arms the visibility window by the entity's configured lock duration.
func (h *Handler) serveLockedMessage(w http.ResponseWriter, r *http.Request, url, lockToken string, lockSecs int) {
	switch r.Method {
	case http.MethodDelete:
		if err := h.mq.DeleteMessage(r.Context(), url, lockToken); err != nil {
			writeLockError(w, err)
			return
		}

		writeEmpty(w, http.StatusOK)
	case http.MethodPut:
		if err := h.mq.ChangeVisibility(r.Context(), url, lockToken, 0); err != nil {
			writeLockError(w, err)
			return
		}

		writeEmpty(w, http.StatusOK)
	case http.MethodPost:
		if err := h.mq.ChangeVisibility(r.Context(), url, lockToken, lockSecs); err != nil {
			writeLockError(w, err)
			return
		}

		writeEmpty(w, http.StatusOK)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
			"locked message accepts DELETE (complete), PUT (abandon) or POST (renew-lock)")
	}
}

func (h *Handler) dataPlaneSend(w http.ResponseWriter, r *http.Request, cfg *queueDataPlane) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "send requires POST")
		return
	}

	body, ok := readMessageBody(w, r, cfg.maxBytes)
	if !ok {
		return
	}

	bp := parseWireBrokerProps(r)
	in := bp.sendInput(cfg.url, body, cfg.ttlSecs)
	in.Attributes = customHeaderProps(r)

	if _, err := h.mq.SendMessage(r.Context(), in); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeEmpty(w, http.StatusCreated)
}

// dataPlaneTopicSend fans a published message out to every subscription whose
// rules it matches (each subscription's filter-only rules are OR'd, mirroring
// real Service Bus). A topic with no subscriptions, or with none whose rules
// match, still returns 201 (the message is accepted and dropped), matching
// Azure. Each matching subscription persists the sender's system properties and
// applies its own default message TTL. Both the well-known system properties
// and the sender's custom application-property headers are evaluated in
// filters.
func (h *Handler) dataPlaneTopicSend(w http.ResponseWriter, r *http.Request, targets []topicSubTarget, maxBytes int64) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "send requires POST")
		return
	}

	bp := parseWireBrokerProps(r)
	custom := customHeaderProps(r)
	filter := bp.filterProps(custom)

	body, ok := readMessageBody(w, r, maxBytes)
	if !ok {
		return
	}

	for _, tgt := range targets {
		if !rulesMatch(tgt.rules, &filter) {
			continue
		}

		in := bp.sendInput(tgt.url, body, tgt.ttlSecs)
		in.Attributes = custom

		if _, err := h.mq.SendMessage(r.Context(), in); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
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

// filterProps projects the well-known system properties, plus the supplied
// custom application properties, a subscription rule filter evaluates against.
func (b *wireBrokerProps) filterProps(custom map[string]string) messageProps {
	return messageProps{
		MessageID:        b.MessageID,
		CorrelationID:    b.CorrelationID,
		Label:            b.Label,
		To:               b.To,
		ReplyTo:          b.ReplyTo,
		SessionID:        b.SessionID,
		ReplyToSessionID: b.ReplyToSessionID,
		ContentType:      b.ContentType,
		Custom:           unquoteProps(custom),
	}
}

// unquoteProps returns the custom properties as a filter sees them. A string
// property travels double-quoted, and the quotes are not part of its value.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-rest-message-properties
func unquoteProps(custom map[string]string) map[string]string {
	out := make(map[string]string, len(custom))

	for k, v := range custom {
		if isQuoted(v) {
			v = strings.ReplaceAll(v[1:len(v)-1], `\"`, `"`)
		}

		out[k] = v
	}

	return out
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

	if ttl := shorterTTL(b.ttlSeconds(), defaultTTLSecs); ttl > 0 {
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

// shorterTTL returns the shorter of two TTLs in seconds, where 0 is no TTL.
func shorterTTL(a, b int) int {
	if a == 0 || b == 0 {
		return max(a, b)
	}

	return min(a, b)
}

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
		azurearm.WriteError(w, http.StatusRequestEntityTooLarge, "PayloadTooLarge", err.Error())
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
		writeDataPlaneError(w, http.StatusForbidden,
			"The message size exceeds the maximum of "+strconv.FormatInt(limit, 10)+" bytes the entity accepts.")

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
	msgs, err := h.mq.ReceiveMessages(r.Context(), mqdriver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if len(msgs) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if err := h.mq.DeleteMessage(r.Context(), url, msgs[0].ReceiptHandle); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeMessage(w, &msgs[0], http.StatusOK)
}

func (h *Handler) dataPlanePeekLock(w http.ResponseWriter, r *http.Request, url string, tgt *dataPlaneTarget) {
	msgs, err := h.mq.ReceiveMessages(r.Context(), mqdriver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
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
	w.Header().Set("Content-Type", cmp.Or(msg.SystemProperties["ContentType"], "application/octet-stream"))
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

// hostNamespace returns the namespace a {namespace}.servicebus.windows.net
// host names, or "" for any other host.
func hostNamespace(host string) string {
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}

	name, ok := strings.CutSuffix(strings.ToLower(host), sbHost)
	if !ok || name == "" || strings.Contains(name, ".") {
		return ""
	}

	return name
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

// deleteBackingQueue removes a subscription/queue's message store, ignoring a
// missing store.
func (h *Handler) deleteBackingQueue(url string) {
	if url == "" {
		return
	}

	_ = h.mq.DeleteQueue(context.Background(), url)
}
