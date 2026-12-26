package pubsub

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	defaultAckDeadlineSeconds = 10
	// defaultMessageRetentionDuration is Pub/Sub's server-assigned subscription
	// message retention when the field is omitted on create: 7 days.
	defaultMessageRetentionDuration = "604800s"
	// defaultExpirationTTL is the ttl of the expirationPolicy Pub/Sub assigns a
	// subscription created without one: 31 days.
	defaultExpirationTTL = "2678400s"
	// subscriptionStateActive is the output-only state real Pub/Sub reports for a
	// healthy subscription.
	subscriptionStateActive = "ACTIVE"
	// defaultMaxDeliveryAttempts is Pub/Sub's default when a deadLetterPolicy
	// sets a dead-letter topic but omits maxDeliveryAttempts.
	defaultMaxDeliveryAttempts = 5
	// deletedTopicName is what real Pub/Sub reports as a subscription's topic
	// after the topic it was attached to is deleted.
	deletedTopicName = "_deleted-topic_"

	maskName              = "name"
	maskTopic             = "topic"
	maskFilter            = "filter"
	maskMessageOrdering   = "enableMessageOrdering"
	maskDetached          = "detached"
	maskState             = "state"
	maskTags              = "tags"
	maskLabels            = "labels"
	maskExpireTime        = "expireTime"
	maskMessageTransforms = "messageTransforms"
	maskMessageRetention  = "messageRetentionDuration"
	maskSchemaSettings    = "schemaSettings"
	maskKmsKeyName        = "kmsKeyName"
	maskStoragePolicy     = "messageStoragePolicy"
)

// storedMessage is one message in a topic's append-only log. Every subscription
// on the topic reads from this shared log by index; per-subscription ack state
// (not the message bytes) is what makes delivery independent, mirroring real
// Pub/Sub fan-out, where each subscription gets its own copy of every message.
type storedMessage struct {
	id          string
	body        string // raw (un-encoded) payload
	attributes  map[string]string
	orderingKey string
	publishTime time.Time
	// depth is the delivery depth of the request that published the message.
	depth int
	// routed marks an event Eventarc put on a trigger's transport topic. No
	// publisher can set it.
	routed bool
}

// topicState holds a topic's message log and IAM policy. Topic existence and
// labels remain owned by the messagequeue driver (the provider layer); this is
// the Pub/Sub-native state the SQS-style driver cannot express.
type topicState struct {
	base     int // index of messages[0]; see retention.go
	messages []storedMessage
	iam      *iamPolicy

	// labels overrides the messagequeue driver's tags once a topic is created or
	// patched through this handler, so topics.patch on labels is reflected on
	// subsequent Get/List. labelsSet distinguishes an explicit empty map from
	// "no override, fall back to the driver's tags".
	labels    map[string]string
	labelsSet bool

	// Extended topic config the SQS-style driver cannot express, persisted here so
	// create/patch round-trip on subsequent Get/List.
	msgRetentionDuration string
	schemaSettings       json.RawMessage
	kmsKeyName           string
	messageStoragePolicy json.RawMessage
	satisfiesPzs         bool
}

// lease is an outstanding (delivered, not-yet-acked) message on a subscription.
type lease struct {
	msgIdx   int
	deadline time.Time
}

// subState is a subscription's full native state: its config (round-tripped
// verbatim) plus independent delivery cursor over its topic's message log.
type subState struct {
	cfg        subscription
	topic      string // projectctx key of the topic whose log backs this subscription
	createTime time.Time

	acked            map[int]bool      // message indices already acknowledged
	outstanding      map[string]*lease // ackID -> leased message
	deliveryAttempts map[int]int       // per-index delivery count (dead-letter surface)
	notBefore        map[int]time.Time // retry-policy backoff per index
	start            int               // first index published after the subscription was created
	end              *int              // set when the topic is deleted: no later index is delivered
	iam              *iamPolicy

	// trigger names the Eventarc trigger that owns this subscription.
	trigger string
	// inflight marks the messages queued for or in delivery to the trigger.
	inflight map[int]bool

	// filter is the parsed (immutable) subscription filter. nil means no filter
	// was set, so every message is deliverable.
	filter filterExpr
}

// snapState captures a subscription's ack cursor for later seek/replay.
type snapState struct {
	topic      string // projectctx key of the snapshotted topic
	end        *int   // set when that topic is deleted, as in subState
	acked      map[int]bool
	labels     map[string]string
	createTime time.Time
	expireTime time.Time
	iam        *iamPolicy
}

// Handler serves Pub/Sub v1 REST requests. Topic existence + labels are backed
// by the messagequeue driver (mq); Pub/Sub-native state (per-topic message log,
// per-subscription delivery cursors, snapshots, IAM) lives here because those
// semantics do not map onto the shared SQS-style driver.
type Handler struct {
	mq mqdriver.MessageQueue

	// defaultProject owns requests and cross-service publishes that name no
	// project. Every map below is keyed by projectctx.Key(project, name).
	defaultProject string

	mu        sync.RWMutex
	topics    map[string]*topicState
	subs      map[string]*subState
	snapshots map[string]*snapState
	schemas   map[string]*schemaState

	// pushDeliverer POSTs the push envelope to a push subscription's endpoint on
	// publish; defaulted to a real-HTTP deliverer so push works in production.
	// functionInvoker invokes any Cloud Function whose eventTrigger targets the
	// topic; nil until the server wires the Cloud Functions handler in.
	pushDeliverer   PushDeliverer
	functionInvoker FunctionInvoker
	// triggers receives the messages of Eventarc's subscriptions, which wait
	// in triggerQueue for one of triggerWorkers.
	triggers       TriggerDeliverer
	triggerQueue   []triggerJob
	triggerWorkers int
	// triggerGen changes when the state is replaced or the handler closes, so
	// deliveries of the old state are dropped; triggerCancel aborts them.
	triggerGen    uint64
	triggerCtx    context.Context //nolint:containedctx // cancels the background deliveries
	triggerCancel context.CancelFunc
	closed        bool
	// retryTimer wakes the earliest pending trigger retry at retryAt.
	retryTimer *time.Timer
	retryAt    time.Time

	ackCounter atomic.Uint64

	// deadLetters are forwards queued under mu, published once it is released.
	deadLetters []deadLetter

	// now is the provider's clock when it has one.
	now func() time.Time
}

// clocked is implemented by the provider mock to share its time source.
type clocked interface {
	Clock() config.Clock
}

// New returns a Pub/Sub handler backed by mq. defaultProject owns calls that
// name no project.
//
// When mq is the provider Pub/Sub mock, the handler attaches to it so the
// provider snapshot carries the native state held here.
func New(mq mqdriver.MessageQueue, defaultProject string) *Handler {
	h := &Handler{
		mq:             mq,
		defaultProject: defaultProject,
		topics:         make(map[string]*topicState),
		subs:           make(map[string]*subState),
		snapshots:      make(map[string]*snapState),
		schemas:        make(map[string]*schemaState),
		pushDeliverer:  newHTTPPushDeliverer(),
		now:            func() time.Time { return time.Now().UTC() },
	}

	if c, ok := mq.(clocked); ok && c.Clock() != nil {
		h.now = func() time.Time { return c.Clock().Now().UTC() }
	}

	if a, ok := mq.(wireAttacher); ok {
		// Attach fails only on a corrupt pending snapshot; the handler then
		// starts empty, the same as before persistence covered it, and the
		// failure is logged so the lost state is visible.
		if err := a.AttachWireState(h); err != nil {
			log.Printf("pubsub: restoring persisted wire state failed, starting empty: %v", err)
		}
	}

	return h
}

// keyFor is the store key of name in project, or in the default project when
// project is empty.
func (h *Handler) keyFor(project, name string) string {
	if project == "" {
		project = h.defaultProject
	}

	return projectctx.Key(project, name)
}

// key is the store key of name in the project the request addressed.
func (h *Handler) key(r *http.Request, name string) string {
	return h.keyFor(projectctx.ProjectOr(r.Context(), h.defaultProject), name)
}

// refKeyIn is the store key of a resource reference. A full name such as
// "projects/{p}/topics/{t}" resolves in its own project, which is how a
// subscription reaches a topic in another project; a short name resolves in
// project.
func (h *Handler) refKeyIn(project, ref string) string {
	if p := projectctx.FromPath(ref); p != "" {
		project = p
	}

	return h.keyFor(project, shortName(ref))
}

// inProject reports whether a store key belongs to project.
func inProject(key, project string) bool {
	p, _, _ := projectctx.Split(key)

	return p == project
}

// topicLog returns the message log for a topic, creating it on first use. The
// caller holds h.mu.
func (h *Handler) topicLog(name string) *topicState {
	ts, ok := h.topics[name]
	if !ok {
		ts = &topicState{}
		h.topics[name] = ts
	}

	return ts
}

// appendMessageLocked records a published message on a topic and returns its id.
// The caller holds h.mu (publish and dead-letter routing from within deliver).
func (h *Handler) appendMessageLocked(topicName string, msg *storedMessage) string {
	ts := h.topicLog(topicName)
	msg.id = fmt.Sprintf("%d", h.ackCounter.Add(1))
	ts.messages = append(ts.messages, *msg)

	return msg.id
}

// newSub registers a subscription that starts fresh: all messages already on
// the topic are treated as consumed, so it only receives future publishes
// (matching real Pub/Sub, where a new subscription has no backlog).
func (h *Handler) newSub(key, topicKey string, cfg *subscription, filter filterExpr) {
	h.subs[key] = h.emptySub(topicKey, cfg, filter)

	ts, ok := h.topics[topicKey]
	if !ok {
		return
	}

	h.subs[key].start = ts.end()
	for i := ts.base; i < ts.end(); i++ {
		h.subs[key].acked[i] = true
	}
}

func (h *Handler) emptySub(topicKey string, cfg *subscription, filter filterExpr) *subState {
	return &subState{
		cfg:              *cfg,
		topic:            topicKey,
		createTime:       h.now(),
		acked:            make(map[int]bool),
		outstanding:      make(map[string]*lease),
		deliveryAttempts: make(map[int]int),
		notBefore:        make(map[int]time.Time),
		filter:           filter,
	}
}

// deliver selects up to maxMessages deliverable messages for a subscription,
// leasing each for ackDeadline. Expired leases are swept first so nacked or
// deadline-lapsed messages redeliver. The caller holds h.mu.
//
// When the subscription has enableMessageOrdering set, delivery additionally
// enforces per-ordering-key sequencing: once a message with a given ordering
// key is outstanding (delivered but not yet acked), no later message sharing
// that key is delivered until the earlier one is acked, matching real Pub/Sub,
// which holds back subsequent same-key messages rather than fanning them out
// concurrently.
func (h *Handler) deliver(sub *subState, maxMessages int) []receivedMessage {
	ts, ok := h.topics[sub.topic]
	if !ok {
		return nil
	}

	now := h.now()
	h.sweepExpired(sub, now)

	leased := leasedIndices(sub)
	ackDeadline := effectiveAckDeadline(sub)
	gate := newOrderingGate(sub.cfg.EnableMessageOrdering)

	// maxMessages is caller-controlled; do not use it as an allocation hint (a
	// huge value would be an unbounded allocation). The append-driven slice grows
	// only as real messages are delivered, and the loop below stops at
	// maxMessages, so the result stays bounded by the actual message count.
	var out []receivedMessage

	for idx := ts.base; idx < ts.end() && idx < sub.endOr(); idx++ {
		if len(out) >= maxMessages {
			break
		}

		if sub.acked[idx] {
			continue
		}

		// Unacked messages neither the subscription nor the topic retains are
		// discarded.
		if !sub.holds(ts, now.Sub(ts.at(idx).publishTime)) {
			sub.acked[idx] = true
			continue
		}

		key := ts.at(idx).orderingKey
		if gate.blocked(key) {
			continue
		}

		if leased[idx] || now.Before(sub.notBefore[idx]) {
			gate.hold(key)
			continue
		}

		msg, delivered := h.tryDeliver(sub, ts, idx, now, ackDeadline)
		if !delivered {
			continue
		}

		gate.hold(key)

		out = append(out, msg)
	}

	return out
}

// orderingGate enforces real Pub/Sub's per-ordering-key sequencing across one
// deliver() call: once a message with a given key is outstanding or has just
// been handed out, later messages sharing that key are held back until the
// earlier one is acked. Gating is a no-op when the subscription has
// enableMessageOrdering disabled or the message carries no ordering key.
type orderingGate struct {
	enabled     bool
	blockedKeys map[string]bool
}

func newOrderingGate(enabled bool) *orderingGate {
	return &orderingGate{enabled: enabled, blockedKeys: make(map[string]bool)}
}

// blocked reports whether a message with this ordering key must be skipped
// this round because an earlier same-key message is still outstanding.
func (g *orderingGate) blocked(key string) bool {
	return g.enabled && key != "" && g.blockedKeys[key]
}

// hold marks key as outstanding, blocking later same-key messages until the
// subscription's ack cursor advances past it.
func (g *orderingGate) hold(key string) {
	if g.enabled && key != "" {
		g.blockedKeys[key] = true
	}
}

// tryDeliver decides one message's fate for a subscription: filtered-out and
// dead-lettered messages are auto-acked and not returned; otherwise the message
// is leased and returned. The caller holds h.mu.
func (h *Handler) tryDeliver(
	sub *subState, ts *topicState, idx int, now time.Time, ackDeadline int,
) (receivedMessage, bool) {
	// A message the filter rejects is never delivered and never backlogged:
	// real Pub/Sub auto-acknowledges it for this subscription.
	if sub.filter != nil && !sub.filter.eval(ts.at(idx).attributes) {
		sub.acked[idx] = true
		return receivedMessage{}, false
	}

	// The limit may already be spent if the dead letter policy was added or
	// tightened after those deliveries.
	if h.deadLetterSpent(sub, idx) {
		return receivedMessage{}, false
	}

	sub.deliveryAttempts[idx]++
	attempts := sub.deliveryAttempts[idx]

	ackID := fmt.Sprintf("ack-%d", h.ackCounter.Add(1))
	sub.outstanding[ackID] = &lease{msgIdx: idx, deadline: now.Add(time.Duration(ackDeadline) * time.Second)}

	attempt := 0
	if len(sub.cfg.DeadLetterPolicy) > 0 {
		attempt = attempts
	}

	return buildReceived(ackID, ts.at(idx), attempt), true
}

func leasedIndices(sub *subState) map[int]bool {
	leased := make(map[int]bool, len(sub.outstanding))
	for _, l := range sub.outstanding {
		leased[l.msgIdx] = true
	}

	return leased
}

func effectiveAckDeadline(sub *subState) int {
	if sub.cfg.AckDeadlineSeconds <= 0 {
		return defaultAckDeadlineSeconds
	}

	return sub.cfg.AckDeadlineSeconds
}

// parseDeadLetter extracts the dead-letter topic reference and effective
// max-delivery-attempts from a subscription's deadLetterPolicy raw JSON.
func parseDeadLetter(raw json.RawMessage) (topicRef string, maxAttempts int, ok bool) {
	if len(raw) == 0 {
		return "", 0, false
	}

	var p deadLetterPolicyJSON
	if err := json.Unmarshal(raw, &p); err != nil || p.DeadLetterTopic == "" {
		return "", 0, false
	}

	maxAttempts = p.MaxDeliveryAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxDeliveryAttempts
	}

	return p.DeadLetterTopic, maxAttempts, true
}

// sweepExpired drops leases whose deadline has passed: the message is dead
// lettered when its attempts are spent, and otherwise redelivered after any
// retry backoff. The caller holds h.mu.
func (h *Handler) sweepExpired(sub *subState, now time.Time) {
	for id, l := range sub.outstanding {
		if now.After(l.deadline) {
			delete(sub.outstanding, id)
			h.deliveryFailed(sub, l.msgIdx, l.deadline)
		}
	}
}

// backoff delays redelivery of idx per the retry policy: exponential from the
// minimum, capped at the maximum, counted from when the delivery failed.
func (s *subState) backoff(idx int, from time.Time) {
	lo, hi, ok := backoffBounds(s.cfg.RetryPolicy)
	if !ok {
		return
	}

	d := lo
	for i := 1; i < s.deliveryAttempts[idx] && d < hi; i++ {
		d *= 2
	}

	s.notBefore[idx] = from.Add(min(d, hi))
}

func buildReceived(ackID string, msg *storedMessage, deliveryAttempt int) receivedMessage {
	return receivedMessage{
		AckID:           ackID,
		DeliveryAttempt: deliveryAttempt,
		Message: pubsubMessage{
			MessageID:   msg.id,
			Data:        encodeData(msg.body),
			Attributes:  msg.attributes,
			OrderingKey: msg.orderingKey,
			PublishTime: msg.publishTime.Format(time.RFC3339Nano),
		},
	}
}
