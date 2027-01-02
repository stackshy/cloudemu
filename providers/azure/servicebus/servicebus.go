// Package servicebus provides an in-memory mock implementation of Azure Service Bus.
package servicebus

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Compile-time check that Mock implements driver.MessageQueue.
var _ driver.MessageQueue = (*Mock)(nil)

const (
	defaultVisibilityTimeout = 30
	maxReceiveMessages       = 10
	deduplicationWindow      = 5 * time.Minute
	// defaultDupDetectionWindow is Service Bus' default duplicate-detection
	// history window when RequiresDuplicateDetection is set without a window.
	defaultDupDetectionWindow = 10 * time.Minute
)

// sbMessage represents an internal message stored in a queue.
type sbMessage struct {
	ID              string
	Body            string
	GroupID         string
	DeduplicationID string
	Attributes      map[string]string
	// SystemProps carries Azure Service Bus brokered-message system properties
	// (MessageId, CorrelationId, Label, SessionId, ...) preserved from the send.
	SystemProps map[string]string
	// SessionID is the message's Service Bus SessionId, promoted from
	// SystemProps["SessionId"] at enqueue so session receive can filter on it in
	// FIFO order. Empty on a non-session entity.
	SessionID     string
	ReceiptHandle string
	VisibleAt     time.Time
	SentAt        time.Time
	ReceiveCount  int
	// SequenceNumber is the entity-scoped, monotonically increasing number the
	// broker stamps on the message at enqueue (Service Bus SequenceNumber).
	SequenceNumber int64
	// EnqueuedAt is when the message became part of the entity: the send time,
	// or the scheduled enqueue time for a scheduled message.
	EnqueuedAt time.Time
	// ExpiresAt is the message's absolute expiration time. The zero value
	// means the message never expires, the default for Service Bus queues
	// (which never set SendMessageInput.MessageTTLSeconds) and for Azure
	// Queue Storage messages sent with messagettl=-1. See isMessageExpired.
	ExpiresAt time.Time
}

// queueData holds the internal state of a single Service Bus queue.
type queueData struct {
	info driver.QueueInfo

	delaySeconds      int
	visibilityTimeout int
	maxMessageSize    int
	messageRetention  int
	createdAt         time.Time
	lastModifiedAt    time.Time
	// requiresDupDetection enables Azure Service Bus MessageId-based duplicate
	// detection; dupDetectionWindow is the look-back window.
	requiresDupDetection bool
	dupDetectionWindow   time.Duration
	dlqConfig            *driver.DeadLetterConfig
	// deadLetterOnExpiration routes an expired message to the dead-letter queue
	// instead of dropping it (Service Bus deadLetteringOnMessageExpiration).
	deadLetterOnExpiration bool
	metadata               map[string]string
	// requiresSession enables Service Bus sessions on the entity: every message
	// must carry a SessionId, and messages are consumed per session.
	requiresSession bool
	// peekLock marks a Service Bus entity or its dead-letter sub-queue, whose
	// locks end when they expire or are released. A Queue Storage store leaves
	// it false: its pop receipts stay valid until the next dequeue. Like
	// deadLetterSources it is derived from dlqConfig (see linkDeadLetter).
	peekLock bool
	// deadLetterSources are the URLs of the stores that dead-letter into this one.
	deadLetterSources []string

	// rt holds the state that changes with message traffic. It locks itself,
	// so a send or receive does not copy the queue's configuration. No other
	// lock is taken while it is held.
	rt *memstore.Cell[queueRuntime] //clonegen:share
}

// queueRuntime is the part of a queue that changes on every send and receive.
type queueRuntime struct {
	// messages is copy-on-write: a writer that removes or changes messages
	// works on its own slice (ownMessages) and replaces each message it changes
	// (updateMessage); a send appends past the length every published copy
	// sees. So clones share it.
	messages []*sbMessage //clonegen:share
	// deduplicationIndex and dedupByMessageID are copy-on-write like messages.
	// The first tracks FIFO DeduplicationIDs, the second the last-seen time per
	// Service Bus MessageId.
	deduplicationIndex map[string]time.Time //clonegen:share
	dedupByMessageID   map[string]time.Time //clonegen:share
	// sessions tracks each session's lock and state, keyed by SessionId.
	sessions map[string]*sessionState
	// lastSequence is the SequenceNumber of the most recently enqueued message.
	lastSequence int64
}

// ownMessages gives r a private message slice, so the caller may remove or
// replace entries without touching a clone that shares the old one.
func (r *queueRuntime) ownMessages() {
	r.messages = slices.Clone(r.messages)
}

// updateMessage replaces message i with a copy changed by fn and returns the
// copy. The caller has called ownMessages.
func (r *queueRuntime) updateMessage(i int, fn func(*sbMessage)) *sbMessage {
	c := *r.messages[i]
	fn(&c)
	r.messages[i] = &c

	return &c
}

// sessionState tracks a single Service Bus session's lock ownership and its
// opaque state blob. Fields are exported so it snapshots directly like
// sbMessage. A zero LockOwner means the session is unlocked.
type sessionState struct {
	LockOwner   string    // opaque receiver/lock id holding the session; "" = unlocked
	LockedUntil time.Time // session-lock expiry
	State       string    // opaque session-state blob (get/set session state)
}

// FunctionTrigger is a function that gets called when a message is sent to a queue.
type FunctionTrigger func(queueURL string, message driver.Message)

// FunctionTriggerSink delivers a message enqueued to a queue to any Azure
// Function bound to that queue by a trigger binding (queueTrigger for Queue
// Storage, serviceBusTrigger for Service Bus). The Azure Functions provider
// implements it. It is wired per Mock instance via SetFunctionTriggerSink so the
// distinct Queue Storage and Service Bus instances each dispatch their own
// binding type, mirroring how Event Grid delivery calls InvokeExternal.
type FunctionTriggerSink interface {
	DeliverFunctionTrigger(ctx context.Context, bindingType, queueName string, body []byte)
}

// TopicFunctionTriggerSink is an optional extension of FunctionTriggerSink for
// Service Bus topic/subscription delivery: a serviceBusTrigger binding may bind
// a (topicName, subscriptionName) pair instead of a queueName, and a message
// published to the topic is fanned out to each subscription's own backing
// store (see PublishToTopic). dispatchFunctionTrigger
// type-asserts for this interface, so a sink that only implements
// FunctionTriggerSink (e.g. a queue-only test double) keeps working unchanged.
type TopicFunctionTriggerSink interface {
	DeliverTopicFunctionTrigger(ctx context.Context, bindingType, topicName, subscriptionName string, body []byte)
}

// Mock is an in-memory mock implementation of the Azure Service Bus service.
type Mock struct {
	containers.Reporter

	queues *memstore.Store[*queueData]
	// namespaces are keyed by namespaceKey. Their queues and subscriptions name
	// stores in queues.
	namespaces *memstore.Store[*namespaceState]
	opts       *config.Options
	mu         sync.RWMutex
	triggers   map[string]FunctionTrigger // queueURL -> trigger
	monitoring mondriver.Monitoring
	// funcSink and triggerBinding wire automatic Azure Function trigger delivery:
	// on each enqueue, funcSink is asked to invoke any function whose function.json
	// declares a triggerBinding-typed binding for the queue. Both are guarded by mu.
	funcSink       FunctionTriggerSink
	triggerBinding string

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, queueName string, metrics map[string]float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(metrics))

	for name, value := range metrics {
		data = append(data, mondriver.MetricDatum{
			Namespace:  "Microsoft.ServiceBus/namespaces",
			MetricName: name,
			Value:      value,
			Unit:       metricUnit(name),
			Dimensions: map[string]string{"queueName": queueName},
			Timestamp:  now,
		})
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// metricUnit is the Azure Monitor unit of a Service Bus metric. Size is Bytes.
// The message metrics are Counts.
func metricUnit(name string) string {
	if name == "Size" {
		return "Bytes"
	}

	return "Count"
}

// New creates a new Service Bus mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:     writes,
		queues:     memstore.New[*queueData](counted),
		namespaces: memstore.New[*namespaceState](counted),
		opts:       opts,
		triggers:   make(map[string]FunctionTrigger),
	}
}

// SetTrigger registers an Azure Function trigger for a queue.
func (m *Mock) SetTrigger(queueURL string, fn FunctionTrigger) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.triggers[queueURL] = fn
}

// RemoveTrigger removes a Function trigger from a queue.
func (m *Mock) RemoveTrigger(queueURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.triggers, queueURL)
}

// SetFunctionTriggerSink wires the Azure Functions provider as the destination
// for this queue surface's automatic trigger deliveries. bindingType is the
// function.json trigger type this surface fires ("queueTrigger" for Queue
// Storage, "serviceBusTrigger" for Service Bus) so only functions bound with
// the matching trigger are invoked. A nil sink disables trigger delivery (the
// default). This is the cross-service seam, analogous to Event Grid's
// SetFunctionInvoker.
func (m *Mock) SetFunctionTriggerSink(sink FunctionTriggerSink, bindingType string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.funcSink = sink
	m.triggerBinding = bindingType
}

// DeliverExternal enqueues body into the queue or topic whose name matches the
// given name. It is used for cross-service delivery such as Event Grid ->
// ServiceBusQueue/ServiceBusTopic, where the source only knows the destination's
// ARM leaf name. A topic is modeled as a queue in this mock, so both resolve the
// same way. Returns NotFound if no queue matches, which callers may ignore for a
// best-effort sink.
func (m *Mock) DeliverExternal(ctx context.Context, name, body string) error {
	var url string

	for _, qd := range m.queues.SortedValues() {
		if qd.info.Name == name {
			url = qd.info.URL
			break
		}
	}

	if url == "" {
		return cerrors.Newf(cerrors.NotFound, "no queue found for name %q", name)
	}

	_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: body})

	return err
}

func checkQueueConfig(cfg *driver.QueueConfig) error {
	if cfg.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "queue name is required")
	}

	if cfg.FIFO && !strings.HasSuffix(cfg.Name, ".fifo") {
		return cerrors.New(cerrors.InvalidArgument, "FIFO queue name must end with .fifo")
	}

	return checkMetadataNames(cfg.Metadata)
}

// CreateQueue creates a new Service Bus queue.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateQueue(_ context.Context, cfg driver.QueueConfig) (*driver.QueueInfo, error) {
	if err := checkQueueConfig(&cfg); err != nil {
		return nil, err
	}

	url := fmt.Sprintf("https://%s.servicebus.windows.net/%s", m.opts.AccountID, cfg.Name)
	arn := idgen.AzureID(m.opts.AccountID, "cloud-mock", "Microsoft.ServiceBus", "queues", cfg.Name)

	if m.queues.Has(url) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "queue %q already exists", cfg.Name)
	}

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	metadata := make(map[string]string, len(cfg.Metadata))
	for k, v := range cfg.Metadata {
		metadata[k] = v
	}

	visibilityTimeout := cfg.VisibilityTimeout
	if visibilityTimeout == 0 {
		visibilityTimeout = defaultVisibilityTimeout
	}

	info := driver.QueueInfo{
		URL:                url,
		ARN:                arn,
		Name:               cfg.Name,
		FIFO:               cfg.FIFO,
		ApproxMessageCount: 0,
		Tags:               tags,
	}

	now := m.opts.Clock.Now()

	dupWindow := cfg.DuplicateDetectionWindow
	if dupWindow <= 0 {
		dupWindow = defaultDupDetectionWindow
	}

	qd := &queueData{
		info:                   info,
		delaySeconds:           cfg.DelaySeconds,
		visibilityTimeout:      visibilityTimeout,
		maxMessageSize:         cfg.MaxMessageSize,
		messageRetention:       cfg.MessageRetention,
		createdAt:              now,
		lastModifiedAt:         now,
		requiresDupDetection:   cfg.RequiresDuplicateDetection,
		dupDetectionWindow:     dupWindow,
		dlqConfig:              cloneDeadLetterConfig(cfg.DeadLetterQueue),
		deadLetterOnExpiration: cfg.DeadLetterOnExpiration,
		metadata:               metadata,
		requiresSession:        cfg.RequiresSession,
		peekLock:               cfg.DeadLetterQueue != nil,
		rt:                     memstore.NewCell(queueRuntime{}, memstore.WithCounter(m.writes)),
	}

	if !m.queues.SetIfAbsent(url, qd) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "queue %q already exists", cfg.Name)
	}

	m.linkDeadLetter(qd)

	result := qd.Clone().info

	return &result, nil
}

// DeleteQueue deletes a Service Bus queue by URL.
func (m *Mock) DeleteQueue(_ context.Context, url string) error {
	if !m.queues.Delete(url) {
		return cerrors.Newf(cerrors.NotFound, "queue %q not found", url)
	}

	return nil
}

// GetQueueInfo retrieves information about a Service Bus queue by URL.
func (m *Mock) GetQueueInfo(_ context.Context, url string) (*driver.QueueInfo, error) {
	qd, ok := m.queues.Get(url)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", url)
	}

	// Only visible messages count towards the approximate message count.
	visible, _ := countMessages(qd.rt.Load().messages, m.opts.Clock.Now())

	info := qd.Clone().info
	info.ApproxMessageCount = visible

	return &info, nil
}

// ListQueues returns all queues whose names match the given prefix.
// If prefix is empty, all queues are returned.
func (m *Mock) ListQueues(_ context.Context, prefix string) ([]driver.QueueInfo, error) {
	all := m.queues.All()

	results := make([]driver.QueueInfo, 0, len(all))

	for _, qd := range all {
		if prefix == "" || strings.HasPrefix(qd.info.Name, prefix) {
			results = append(results, qd.Clone().info)
		}
	}

	return results, nil
}

// SendMessage sends a message to the specified Service Bus queue.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) SendMessage(ctx context.Context, input driver.SendMessageInput) (*driver.SendMessageOutput, error) {
	qd, ok := m.queues.Get(input.QueueURL)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", input.QueueURL)
	}

	res, err := m.enqueue(qd, &input)
	if err != nil {
		return nil, err
	}

	// A duplicate send is silently accepted but not re-enqueued, so it fires no
	// trigger and emits no incoming-message metric.
	if res.msg == nil {
		return &driver.SendMessageOutput{MessageID: res.dupID}, nil
	}

	// Triggers run after the queue's runtime lock is released: a function
	// invoked by a trigger may re-enqueue to this same queue, which would
	// deadlock if fired while the lock is still held. The recursion guard
	// threaded through ctx bounds any self-referential enqueue→invoke→enqueue
	// chain (see dispatchFunctionTrigger / lambda.InvokeExternal).
	m.fireTrigger(input.QueueURL, res.msg)
	m.dispatchFunctionTrigger(ctx, res.queueName, res.msg)

	m.emitMetric(ctx, res.queueName, map[string]float64{
		"IncomingMessages": 1, "Size": float64(len(input.Body)),
	})

	return &driver.SendMessageOutput{
		MessageID:  res.msg.ID,
		ExpiresAt:  res.msg.ExpiresAt,
		PopReceipt: res.msg.ReceiptHandle,
		InsertedAt: res.msg.SentAt,
		VisibleAt:  res.msg.VisibleAt,
	}, nil
}

// enqueueResult carries what SendMessage needs after the queue lock is released:
// the stored message, which is read-only, and the queue's name for trigger dispatch. A nil msg with a
// non-empty dupID means the send was a silently-accepted duplicate that was not
// re-enqueued (so it fires no trigger).
type enqueueResult struct {
	msg       *sbMessage
	queueName string
	dupID     string
}

// enqueue validates and appends one message.
func (m *Mock) enqueue(qd *queueData, input *driver.SendMessageInput) (enqueueResult, error) {
	if err := validateFIFORequirements(qd, input); err != nil {
		return enqueueResult{}, err
	}

	// A session-enabled entity requires every message to carry a SessionId (real
	// Azure rejects a session-less send with InvalidOperation → 400).
	sessionID := input.SystemProperties["SessionId"]
	if qd.requiresSession && sessionID == "" {
		return enqueueResult{}, cerrors.New(cerrors.InvalidArgument, "SessionId is required for a session-enabled entity")
	}

	now := m.opts.Clock.Now()

	res := enqueueResult{queueName: qd.info.Name}

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		// A repeat DeduplicationID (FIFO) or MessageId (Service Bus dup-detection)
		// inside the window is silently accepted but not re-enqueued.
		if existingID, found := findSendDuplicate(qd, r, input, now); found {
			res.dupID = existingID

			return nil
		}

		msg := buildSendMessage(input, sessionID, now, qd.delaySeconds)
		r.lastSequence++
		msg.SequenceNumber = r.lastSequence
		r.messages = append(r.messages, msg)
		recordSendDedup(qd, r, input, now)

		res.msg = msg

		return nil
	})

	return res, nil
}

// dispatchFunctionTrigger forwards a just-enqueued message to the Azure Functions
// provider so any function bound to this queue fires. It is a no-op when no sink
// is wired (the default, and every non-Azure-Functions deployment). Called after
// the queue lock is released; see SendMessage.
//
// A queue backing a topic subscription (see subscriptionEntity) is dispatched as
// a topic/subscription trigger instead of a queueName trigger when the sink
// supports it, since that queue is an internal fan-out target a serviceBusTrigger
// binding never names directly (real Azure Functions binds (topicName,
// subscriptionName) for a topic, not the internal per-subscription store).
func (m *Mock) dispatchFunctionTrigger(ctx context.Context, queueName string, msg *sbMessage) {
	m.mu.RLock()
	sink := m.funcSink
	bindingType := m.triggerBinding
	m.mu.RUnlock()

	if sink == nil {
		return
	}

	if topic, sub, ok := subscriptionEntity(queueName); ok {
		if topicSink, ok := sink.(TopicFunctionTriggerSink); ok {
			topicSink.DeliverTopicFunctionTrigger(ctx, bindingType, topic, sub, []byte(msg.Body))
			return
		}
	}

	sink.DeliverFunctionTrigger(ctx, bindingType, queueName, []byte(msg.Body))
}

// The "{namespace}/{topic}/subscriptions/{sub}" entity name a topic
// subscription's backing queue is created with (see PutSubscription), which
// subscriptionEntity recognizes.
const (
	subscriptionSegment        = "subscriptions"
	subscriptionEntitySegments = 4
)

// subscriptionEntity reports whether name is a topic subscription's backing
// queue name and, if so, the topic and subscription it belongs to. Service Bus
// namespace, topic and subscription names cannot contain "/", so the 4-segment
// shape unambiguously identifies this internal addressing convention.
func subscriptionEntity(name string) (topic, sub string, ok bool) {
	segs := strings.Split(name, "/")
	if len(segs) != subscriptionEntitySegments || segs[2] != subscriptionSegment {
		return "", "", false
	}

	return segs[1], segs[3], true
}

// findSendDuplicate reports an already-accepted message id when input is a FIFO
// (DeduplicationID) or Service Bus (MessageId) duplicate within the dedup window.
func findSendDuplicate(qd *queueData, r *queueRuntime, input *driver.SendMessageInput, now time.Time) (string, bool) {
	if id, found := findDuplicate(qd, r, input, now); found {
		return id, true
	}

	return findMessageIDDuplicate(qd, r, input, now)
}

// buildSendMessage constructs the stored message from a send, copying the caller
// maps and resolving the effective visibility/expiry. TimeToLive is measured
// from the message's active time (visibleAt), so a scheduled message with a TTL
// shorter than its delay still survives until at least its scheduled enqueue.
func buildSendMessage(input *driver.SendMessageInput, sessionID string, now time.Time, queueDelay int) *sbMessage {
	attrs := make(map[string]string, len(input.Attributes))
	for k, v := range input.Attributes {
		attrs[k] = v
	}

	sysProps := make(map[string]string, len(input.SystemProperties))
	for k, v := range input.SystemProperties {
		sysProps[k] = v
	}

	delaySeconds := input.DelaySeconds
	if delaySeconds == 0 {
		delaySeconds = queueDelay
	}

	visibleAt := now.Add(seconds(delaySeconds))
	if input.ScheduledEnqueueTime.After(visibleAt) {
		visibleAt = input.ScheduledEnqueueTime
	}

	return &sbMessage{
		ID:              idgen.SyntheticGUID(idgen.GenerateID("sb-msg-")),
		Body:            input.Body,
		GroupID:         input.GroupID,
		DeduplicationID: input.DeduplicationID,
		Attributes:      attrs,
		SystemProps:     sysProps,
		SessionID:       sessionID,
		// A pop receipt minted at enqueue lets the message be deleted/updated with
		// the Put Message-returned receipt before its first dequeue.
		ReceiptHandle: idgen.SyntheticGUID(idgen.GenerateID("sb-lock-")),
		VisibleAt:     visibleAt,
		SentAt:        now,
		EnqueuedAt:    visibleAt,
		ExpiresAt:     computeExpiry(visibleAt, input.MessageTTLSeconds),
	}
}

// recordSendDedup updates the FIFO and Service Bus duplicate-detection indexes
// for a just-enqueued message.
func recordSendDedup(qd *queueData, r *queueRuntime, input *driver.SendMessageInput, now time.Time) {
	if qd.info.FIFO && input.DeduplicationID != "" {
		r.deduplicationIndex = withSeen(r.deduplicationIndex, input.DeduplicationID, now)
	}

	if qd.requiresDupDetection {
		if mid := messageIDOf(input); mid != "" {
			r.dedupByMessageID = withSeen(r.dedupByMessageID, mid, now)
		}
	}
}

// withSeen returns a copy of index with id last seen at now.
func withSeen(index map[string]time.Time, id string, now time.Time) map[string]time.Time {
	out := maps.Clone(index)
	if out == nil {
		out = map[string]time.Time{}
	}

	out[id] = now

	return out
}

// fireTrigger invokes any registered Function trigger for the queue.
func (m *Mock) fireTrigger(queueURL string, msg *sbMessage) {
	m.mu.RLock()
	trigger := m.triggers[queueURL]
	m.mu.RUnlock()

	if trigger == nil {
		return
	}

	trigger(queueURL, driver.Message{
		MessageID:  msg.ID,
		Body:       msg.Body,
		Attributes: msg.Attributes,
		GroupID:    msg.GroupID,
	})
}

func validateFIFORequirements(qd *queueData, input *driver.SendMessageInput) error {
	if !qd.info.FIFO {
		return nil
	}

	if input.GroupID == "" {
		return cerrors.New(cerrors.InvalidArgument, "GroupID is required for FIFO queues")
	}

	if input.DeduplicationID == "" {
		return cerrors.New(cerrors.InvalidArgument, "DeduplicationID is required for FIFO queues")
	}

	return nil
}

// messageIDOf returns the Azure Service Bus MessageId a send carried, or "" when
// none was set (an empty MessageId is never deduplicated, matching real SB).
func messageIDOf(input *driver.SendMessageInput) string {
	if input.SystemProperties == nil {
		return ""
	}

	return input.SystemProperties["MessageId"]
}

// findMessageIDDuplicate reports whether a send repeats a MessageId already seen
// within the duplicate-detection window on a RequiresDuplicateDetection queue,
// returning the driver id of the surviving message when it is still enqueued.
func findMessageIDDuplicate(
	qd *queueData, r *queueRuntime, input *driver.SendMessageInput, now time.Time,
) (string, bool) {
	if !qd.requiresDupDetection {
		return "", false
	}

	mid := messageIDOf(input)
	if mid == "" {
		return "", false
	}

	seenAt, ok := r.dedupByMessageID[mid]
	if !ok || now.Sub(seenAt) >= qd.dupDetectionWindow {
		return "", false
	}

	for _, existing := range r.messages {
		if existing.SystemProps["MessageId"] == mid {
			return existing.ID, true
		}
	}

	// The original was already consumed but the MessageId is still within the
	// detection window, so the duplicate is still dropped.
	return mid, true
}

func findDuplicate(qd *queueData, r *queueRuntime, input *driver.SendMessageInput, now time.Time) (string, bool) {
	if !qd.info.FIFO || input.DeduplicationID == "" {
		return "", false
	}

	sentAt, ok := r.deduplicationIndex[input.DeduplicationID]
	if !ok {
		return "", false
	}

	if now.Sub(sentAt) >= deduplicationWindow {
		return "", false
	}

	for _, existing := range r.messages {
		if existing.DeduplicationID == input.DeduplicationID {
			return existing.ID, true
		}
	}

	return "", false
}

// ReceiveMessages receives messages from the specified Service Bus queue.
// Returns messages where VisibleAt <= now, and sets a new VisibleAt based on the visibility timeout.
func (m *Mock) ReceiveMessages(ctx context.Context, input driver.ReceiveMessageInput) ([]driver.Message, error) {
	qd, ok := m.queues.Get(input.QueueURL)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", input.QueueURL)
	}

	m.sweepDeadLetterSources(qd)

	return m.receive(ctx, qd, clampMaxMessages(input.MaxMessages), input.VisibilityTimeout, plainReceiveAccept(qd)), nil
}

// receive takes up to maxMessages visible messages that accept allows (nil
// allows all) and locks each for visibilityTimeout seconds, the queue's own
// timeout when 0.
func (m *Mock) receive(ctx context.Context,
	qd *queueData, maxMessages, visibilityTimeout int, accept func(*sbMessage) bool,
) []driver.Message {
	if visibilityTimeout == 0 {
		visibilityTimeout = qd.visibilityTimeout
	}

	dlq := m.deadLetterStore(qd)
	req := receiveRequest{
		maxMessages: maxMessages, visibilityTimeout: visibilityTimeout, now: m.opts.Clock.Now(),
		accept: accept, hasDLQ: dlq != nil,
	}

	var (
		results   []driver.Message
		toDLQ     []deadLetter
		remaining int
	)

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		results, toDLQ = collectVisibleMessages(qd, r, &req)
		remaining = len(r.messages)

		return nil
	})

	m.moveToDLQ(dlq, toDLQ)

	m.emitMetric(ctx, qd.info.Name, map[string]float64{
		"OutgoingMessages": float64(len(results)), "ActiveMessages": float64(remaining),
	})

	return results
}

// plainReceiveAccept is the predicate for a plain (non-session) receive. On a
// session entity it accepts nothing: Service Bus sessions are consumed only via
// the session receiver, so a plain REST receive against a session queue returns
// empty, matching real Azure (where session receive is not available over REST).
// On a non-session entity it returns nil, accepting every message unchanged.
func plainReceiveAccept(qd *queueData) func(*sbMessage) bool {
	if !qd.requiresSession {
		return nil
	}

	return func(*sbMessage) bool { return false }
}

func clampMaxMessages(maxMessages int) int {
	if maxMessages <= 0 {
		return 1
	}

	if maxMessages > maxReceiveMessages {
		return maxReceiveMessages
	}

	return maxMessages
}

// receiveRequest is what one receive call asks of a queue. The accept
// predicate (nil accepts every message) lets the plain and session receive
// paths share one collector: the plain path skips session messages on a
// session entity, the session path selects a single SessionId.
type receiveRequest struct {
	maxMessages       int
	visibilityTimeout int
	now               time.Time
	accept            func(*sbMessage) bool
	// hasDLQ reports that the queue's dead-letter store exists. Without it an
	// exhausted message stays on the queue instead of being lost.
	hasDLQ bool
}

// deadLetter is a message taken off a queue to go to its dead-letter queue.
type deadLetter struct {
	msg                 *sbMessage
	reason, description string
}

// collectVisibleMessages gathers up to maxMessages visible messages, dropping
// expired ones and the ones past the delivery limit. It returns the messages
// the caller must move to the dead-letter queue.
func collectVisibleMessages(
	qd *queueData, r *queueRuntime, req *receiveRequest,
) (messages []driver.Message, toDLQ []deadLetter) {
	messages = []driver.Message{}

	r.ownMessages()

	kept := r.messages[:0]

	for i, msg := range r.messages {
		if len(messages) >= req.maxMessages || (req.accept != nil && !req.accept(msg)) {
			kept = append(kept, msg)

			continue
		}

		fate, letters := qd.triage(msg, req)
		toDLQ = append(toDLQ, letters...)

		switch fate {
		case fateKept:
			kept = append(kept, msg)
		case fateRemoved:
		case fateDelivered:
			kept = append(kept, r.updateMessage(i, func(c *sbMessage) {
				c.ReceiveCount++
				messages = append(messages, buildReceivedMessage(c, req.visibilityTimeout, req.now))
			}))
		}
	}

	r.messages = kept

	return messages, toDLQ
}

// messageFate is what a receive does with a message.
type messageFate int

const (
	fateDelivered messageFate = iota
	fateKept                  // stays on the queue, undelivered
	fateRemoved               // leaves the queue, undelivered
)

// triage decides the fate of a message that a receive looks at, and returns
// what a removed one leaves for the dead-letter queue.
func (qd *queueData) triage(msg *sbMessage, req *receiveRequest) (messageFate, []deadLetter) {
	locked := msg.VisibleAt.After(req.now)

	switch {
	// Expiry does not touch a message that is locked for delivery.
	case isMessageExpired(msg, req.now) && (!qd.peekLock || !locked):
		return fateRemoved, qd.expiredLetters(msg)
	case locked || (qd.exhausted(msg) && !req.hasDLQ):
		return fateKept, nil
	// The attempt that crossed the limit is never delivered, so the
	// dead-lettered copy carries the count of real deliveries.
	case qd.exhausted(msg):
		return fateRemoved, []deadLetter{qd.exhaustedLetter(msg)}
	default:
		return fateDelivered, nil
	}
}

// expiredLetters is what an expired message (Azure Queue Storage's per-message
// messagettl / Service Bus defaultMessageTimeToLive) leaves for the dead-letter
// queue: itself when dead-lettering-on-expiration is enabled, else nothing.
func (qd *queueData) expiredLetters(msg *sbMessage) []deadLetter {
	if !qd.deadLetterOnExpiration || qd.dlqConfig == nil {
		return nil
	}

	return []deadLetter{{msg: msg, reason: ReasonTTLExpired, description: descTTLExpired}}
}

// exhausted reports whether msg has used up its delivery attempts.
func (qd *queueData) exhausted(msg *sbMessage) bool {
	return qd.dlqConfig != nil && qd.dlqConfig.MaxReceiveCount > 0 && msg.ReceiveCount >= qd.dlqConfig.MaxReceiveCount
}

func (qd *queueData) exhaustedLetter(msg *sbMessage) deadLetter {
	return deadLetter{
		msg: msg, reason: ReasonMaxDeliveryCountExceeded,
		description: fmt.Sprintf(descMaxDeliveryFmt, qd.dlqConfig.MaxReceiveCount),
	}
}

// deadLetterStore returns the store qd dead-letters into, nil when it has none
// or the store does not exist.
func (m *Mock) deadLetterStore(qd *queueData) *queueData {
	if qd.dlqConfig == nil {
		return nil
	}

	dlq, _ := m.queues.Get(qd.dlqConfig.TargetQueueURL)

	return dlq
}

// sweepDeadLetters dead-letters every unlocked message that has used up its
// delivery attempts or outlived its TTL. Service Bus moves a message as soon as
// its last delivery is abandoned or its lock lapses, without waiting for
// another receive, so counts read after that must already show it. Entities
// without a dead-letter queue are left to the receive path.
func (m *Mock) sweepDeadLetters(qd *queueData) {
	if qd.dlqConfig == nil {
		return
	}

	var toDLQ []deadLetter

	dlq := m.deadLetterStore(qd)
	now := m.opts.Clock.Now()

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		r.ownMessages()
		r.messages = slices.DeleteFunc(r.messages, func(msg *sbMessage) bool {
			switch {
			case msg.VisibleAt.After(now):
				return false
			case isMessageExpired(msg, now):
				toDLQ = append(toDLQ, qd.expiredLetters(msg)...)
				return true
			case dlq != nil && qd.exhausted(msg):
				toDLQ = append(toDLQ, qd.exhaustedLetter(msg))
				return true
			default:
				return false
			}
		})

		return nil
	})

	m.moveToDLQ(dlq, toDLQ)
}

// buildReceivedMessage locks msg for this receive and returns the caller's view.
func buildReceivedMessage(msg *sbMessage, visibilityTimeout int, now time.Time) driver.Message {
	// Generate a new receipt handle (lock token) for this receive.
	receiptHandle := idgen.SyntheticGUID(idgen.GenerateID("sb-lock-"))
	msg.ReceiptHandle = receiptHandle
	msg.VisibleAt = now.Add(seconds(visibilityTimeout))

	attrs := make(map[string]string, len(msg.Attributes))
	for k, v := range msg.Attributes {
		attrs[k] = v
	}

	sysProps := make(map[string]string, len(msg.SystemProps))
	for k, v := range msg.SystemProps {
		sysProps[k] = v
	}

	return driver.Message{
		MessageID:        msg.ID,
		ReceiptHandle:    receiptHandle,
		Body:             msg.Body,
		Attributes:       attrs,
		SystemProperties: sysProps,
		GroupID:          msg.GroupID,
		ReceiveCount:     msg.ReceiveCount,
		ExpiresAt:        msg.ExpiresAt,
		InsertedAt:       msg.SentAt,
		SequenceNumber:   sequenceString(msg.SequenceNumber),
		EnqueuedAt:       msg.EnqueuedAt,
		LockedUntil:      msg.VisibleAt,
	}
}

// sequenceString renders a SequenceNumber, leaving it empty for a message
// stored before sequence numbers were assigned.
func sequenceString(n int64) string {
	if n == 0 {
		return ""
	}

	return strconv.FormatInt(n, 10)
}

// Dead-letter reasons Service Bus stamps on a message it moves to the
// dead-letter sub-queue, carried as the DeadLetterReason and
// DeadLetterErrorDescription application properties.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-dead-letter-queues
const (
	// AttrDeadLetterReason and AttrDeadLetterErrorDescription are the
	// application-property names of the dead-letter reason and description.
	AttrDeadLetterReason           = "DeadLetterReason"
	AttrDeadLetterErrorDescription = "DeadLetterErrorDescription"

	ReasonMaxDeliveryCountExceeded = "MaxDeliveryCountExceeded"
	ReasonTTLExpired               = "TTLExpiredException"

	descMaxDeliveryFmt = "Message could not be consumed after %d delivery attempts."
	descTTLExpired     = "The message expired and was dead lettered."
)

// deadLettered is the copy of a message a dead-letter queue stores, with its
// dead-letter reason. Dead-lettered messages do not carry the source TTL
// (ExpiresAt stays zero), matching Service Bus, where the DLQ has its own
// retention. The original SequenceNumber, EnqueuedTime and delivery count are
// kept, as Service Bus does.
func deadLettered(l *deadLetter, now time.Time) *sbMessage {
	msg := l.msg

	attrs := make(map[string]string, len(msg.Attributes)+2) //nolint:mnd // reason + description
	for k, v := range msg.Attributes {
		attrs[k] = v
	}

	attrs[AttrDeadLetterReason] = l.reason
	attrs[AttrDeadLetterErrorDescription] = l.description

	return &sbMessage{
		ID:             msg.ID,
		Body:           msg.Body,
		GroupID:        msg.GroupID,
		Attributes:     attrs,
		SystemProps:    msg.SystemProps,
		SequenceNumber: msg.SequenceNumber,
		EnqueuedAt:     msg.EnqueuedAt,
		ReceiveCount:   msg.ReceiveCount,
		VisibleAt:      now,
		SentAt:         now,
	}
}

// moveToDLQ adds messages taken off a queue to its dead-letter queue. The
// caller has released the source's runtime lock.
func (m *Mock) moveToDLQ(dlq *queueData, letters []deadLetter) {
	if dlq == nil || len(letters) == 0 {
		return
	}

	now := m.opts.Clock.Now()

	_ = dlq.rt.Mutate(func(r *queueRuntime) error {
		for i := range letters {
			r.messages = append(r.messages, deadLettered(&letters[i], now))
		}

		return nil
	})
}

// lockHeld reports whether a message's peek-lock can still settle it. A Service
// Bus store refuses an expired or abandoned lock; a Queue Storage pop receipt
// stays valid until the next dequeue.
func lockHeld(qd *queueData, msg *sbMessage, now time.Time) bool {
	return !qd.peekLock || msg.VisibleAt.After(now)
}

// DeleteMessage deletes (completes) a message from the specified queue using its receipt handle (lock token).
func (m *Mock) DeleteMessage(ctx context.Context, queueURL, receiptHandle string) error {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	if err := qd.rt.Mutate(func(r *queueRuntime) error {
		i, err := m.lockedMessage(qd, r, receiptHandle)
		if err != nil {
			return err
		}

		r.ownMessages()
		r.messages = slices.Delete(r.messages, i, i+1)

		return nil
	}); err != nil {
		return err
	}

	m.emitMetric(ctx, qd.info.Name, map[string]float64{"CompletedMessages": 1})

	return nil
}

// lockedMessage returns the index of the message receiptHandle can settle.
func (m *Mock) lockedMessage(qd *queueData, r *queueRuntime, receiptHandle string) (int, error) {
	now := m.opts.Clock.Now()

	i := slices.IndexFunc(r.messages, func(msg *sbMessage) bool {
		return msg.ReceiptHandle == receiptHandle && lockHeld(qd, msg, now)
	})
	if i < 0 {
		return 0, cerrors.Newf(cerrors.NotFound, "message with receipt handle %q not found", receiptHandle)
	}

	return i, nil
}

// ChangeVisibility changes the lock duration (visibility timeout) of a message in the specified queue.
func (m *Mock) ChangeVisibility(_ context.Context, queueURL, receiptHandle string, timeout int) error {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	if err := qd.rt.Mutate(func(r *queueRuntime) error {
		i, err := m.lockedMessage(qd, r, receiptHandle)
		if err != nil {
			return err
		}

		r.ownMessages()
		r.updateMessage(i, func(msg *sbMessage) {
			msg.VisibleAt = m.opts.Clock.Now().Add(seconds(timeout))
		})

		return nil
	}); err != nil {
		return err
	}

	m.sweepDeadLetters(qd)

	return nil
}

// SendMessageBatch sends up to 10 messages to the specified Service Bus queue.
func (m *Mock) SendMessageBatch(
	ctx context.Context, queue string, entries []driver.BatchSendEntry,
) (*driver.BatchSendResult, error) {
	if len(entries) > driver.MaxBatchSize {
		return nil, cerrors.Newf(
			cerrors.InvalidArgument, "batch size %d exceeds max %d", len(entries), driver.MaxBatchSize,
		)
	}

	result := &driver.BatchSendResult{}

	for _, entry := range entries {
		input := batchEntryToSendInput(queue, &entry)

		out, err := m.SendMessage(ctx, input)
		if err != nil {
			result.Failed = append(result.Failed, driver.BatchSendFailEntry{
				ID: entry.ID, Code: "SendFailure", Message: err.Error(),
			})

			continue
		}

		result.Successful = append(result.Successful, driver.BatchSendResultEntry{
			ID: entry.ID, MessageID: out.MessageID,
		})
	}

	return result, nil
}

func batchEntryToSendInput(queue string, entry *driver.BatchSendEntry) driver.SendMessageInput {
	return driver.SendMessageInput{
		QueueURL:        queue,
		Body:            entry.Body,
		DelaySeconds:    entry.DelaySeconds,
		GroupID:         entry.GroupID,
		DeduplicationID: entry.DeduplicationID,
		Attributes:      entry.Attributes,
	}
}

// DeleteMessageBatch deletes up to 10 messages from the specified Service Bus queue.
func (m *Mock) DeleteMessageBatch(
	ctx context.Context, queue string, entries []driver.BatchDeleteEntry,
) (*driver.BatchDeleteResult, error) {
	if len(entries) > driver.MaxBatchSize {
		return nil, cerrors.Newf(
			cerrors.InvalidArgument, "batch size %d exceeds max %d", len(entries), driver.MaxBatchSize,
		)
	}

	result := &driver.BatchDeleteResult{}

	for _, entry := range entries {
		err := m.DeleteMessage(ctx, queue, entry.ReceiptHandle)
		if err != nil {
			result.Failed = append(result.Failed, driver.BatchSendFailEntry{
				ID: entry.ID, Code: "DeleteFailure", Message: err.Error(),
			})

			continue
		}

		result.Successful = append(result.Successful, entry.ID)
	}

	return result, nil
}

// ReceiveMessagesWithOptions receives messages with configurable options.
func (m *Mock) ReceiveMessagesWithOptions(
	ctx context.Context, queue string, opts driver.ReceiveOptions,
) ([]driver.Message, error) {
	qd, ok := m.queues.Get(queue)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", queue)
	}

	m.sweepDeadLetterSources(qd)

	return m.receive(ctx, qd, clampMaxMessages(opts.MaxMessages), opts.VisibilityTimeout, plainReceiveAccept(qd)), nil
}

// GetQueueAttributes returns detailed attributes of the specified queue.
func (m *Mock) GetQueueAttributes(
	_ context.Context, queue string,
) (*driver.QueueAttributes, error) {
	qd, ok := m.queues.Get(queue)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", queue)
	}

	m.sweepDeadLetterSources(qd)

	m.sweepDeadLetters(qd)

	now := m.opts.Clock.Now()
	messages := qd.rt.Load().messages
	visible, notVisible := countMessages(messages, now)

	return &driver.QueueAttributes{
		ApproximateDelayedCount:    countScheduled(messages, now),
		DelaySeconds:               qd.delaySeconds,
		MaximumMessageSize:         qd.maxMessageSize,
		MessageRetentionPeriod:     qd.messageRetention,
		VisibilityTimeout:          qd.visibilityTimeout,
		ApproximateMessageCount:    visible,
		ApproximateNotVisibleCount: notVisible,
		CreatedAt:                  qd.createdAt,
		LastModifiedAt:             qd.lastModifiedAt,
		FifoQueue:                  qd.info.FIFO,
	}, nil
}

// SetQueueAttributes updates the attributes of the specified queue.
func (m *Mock) SetQueueAttributes(
	_ context.Context, queue string, attrs map[string]int,
) error {
	return m.editQueue(queue, func(qd *queueData) {
		applyQueueAttributes(qd, attrs)
		qd.lastModifiedAt = m.opts.Clock.Now()
	})
}

// editQueue changes the configuration of the queue at url.
func (m *Mock) editQueue(url string, fn func(*queueData)) error {
	found, _ := m.queues.Mutate(url, func(p **queueData) error {
		fn(*p)

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "queue %q not found", url)
	}

	return nil
}

func applyQueueAttributes(qd *queueData, attrs map[string]int) {
	if v, ok := attrs["DelaySeconds"]; ok {
		qd.delaySeconds = v
	}

	if v, ok := attrs[attrVisibilityTimeout]; ok {
		qd.visibilityTimeout = v
	}

	if v, ok := attrs["MaximumMessageSize"]; ok {
		qd.maxMessageSize = v
	}

	if v, ok := attrs["MessageRetentionPeriod"]; ok {
		qd.messageRetention = v
	}

	// MaxDeliveryCount reconfigures the dead-letter threshold (Service Bus
	// maxDeliveryCount): lowering it dead-letters already-enqueued messages at the
	// new threshold on their next delivery attempt.
	if v, ok := attrs[attrMaxDeliveryCount]; ok && qd.dlqConfig != nil {
		qd.dlqConfig.MaxReceiveCount = v
	}

	applyEntityAttributes(qd, attrs)
}

// applyEntityAttributes applies the settings only Service Bus entities have.
func applyEntityAttributes(qd *queueData, attrs map[string]int) {
	if v, ok := attrs[propRequiresSession]; ok {
		qd.requiresSession = v != 0
	}

	if v, ok := attrs[propRequiresDupDetect]; ok {
		qd.requiresDupDetection = v != 0
	}

	if v := attrs[attrDupDetectionWindow]; v > 0 {
		qd.dupDetectionWindow = seconds(v)
	}

	// DeadLetterOnExpiration toggles Service Bus'
	// deadLetteringOnMessageExpiration (encoded 0/1 over the int-only map).
	if v, ok := attrs[attrDeadLetterOnExpiration]; ok {
		qd.deadLetterOnExpiration = v != 0
	}
}

// PurgeQueue removes all messages from the specified queue.
func (m *Mock) PurgeQueue(_ context.Context, queue string) error {
	return m.editQueue(queue, func(qd *queueData) {
		_ = qd.rt.Mutate(func(r *queueRuntime) error {
			r.messages = nil

			return nil
		})

		qd.lastModifiedAt = m.opts.Clock.Now()
	})
}

func countMessages(messages []*sbMessage, now time.Time) (visible, notVisible int) {
	for _, msg := range messages {
		if msg.VisibleAt.After(now) {
			notVisible++
		} else {
			visible++
		}
	}

	return visible, notVisible
}

// countScheduled counts messages not yet enqueued: scheduled or delayed ones
// that have never been delivered. A locked message is also invisible but has a
// delivery count, so it stays active.
func countScheduled(messages []*sbMessage, now time.Time) int {
	n := 0

	for _, msg := range messages {
		if msg.ReceiveCount == 0 && msg.VisibleAt.After(now) {
			n++
		}
	}

	return n
}
