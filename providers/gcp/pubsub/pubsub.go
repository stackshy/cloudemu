// Package pubsub provides an in-memory mock implementation of GCP Pub/Sub.
package pubsub

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements driver.MessageQueue.
var _ driver.MessageQueue = (*Mock)(nil)

const (
	defaultVisibilityTimeout = 30
	maxReceiveMessages       = 10
	deduplicationWindow      = 5 * time.Minute
)

// pubsubMessage represents an internal message stored in a topic/subscription.
type pubsubMessage struct {
	ID              string
	Body            string
	GroupID         string
	DeduplicationID string
	Attributes      map[string]string
	ReceiptHandle   string
	VisibleAt       time.Time
	SentAt          time.Time
	ReceiveCount    int
}

// queueData holds the internal state of a single Pub/Sub topic+subscription pair.
type queueData struct {
	info driver.QueueInfo

	delaySeconds      int
	visibilityTimeout int
	maxMessageSize    int
	messageRetention  int
	createdAt         time.Time
	lastModifiedAt    time.Time
	dlqConfig         *driver.DeadLetterConfig

	// topic has its own lock, so a topic changes while a message is handled.
	topic *memstore.Cell[topicState] //clonegen:share
	// rt holds the state that changes with message traffic. It locks itself,
	// so a send or receive does not copy the queue's configuration. No other
	// lock is taken while it is held.
	rt *memstore.Cell[queueRuntime] //clonegen:share
}

// queueRuntime is the part of a queue that changes on every send and receive.
type queueRuntime struct {
	// messages is copy-on-write: a writer that removes or changes messages
	// works on its own slice and replaces each message it changes
	// (updateMessage); a send appends past the length every published copy
	// sees. So clones share it.
	messages []*pubsubMessage //clonegen:share
	// deduplicationIndex is copy-on-write: a send replaces the whole map.
	deduplicationIndex map[string]time.Time //clonegen:share
}

// updateMessage replaces message i with a copy changed by fn and returns the
// copy. The caller owns the slice.
func (r *queueRuntime) updateMessage(i int, fn func(*pubsubMessage)) *pubsubMessage {
	msg := *r.messages[i]
	fn(&msg)
	r.messages[i] = &msg

	return &msg
}

// FunctionTrigger is a function that gets called when a message is published to a topic.
type FunctionTrigger func(queueURL string, message driver.Message)

// Mock is an in-memory mock implementation of the GCP Pub/Sub service.
type Mock struct {
	queues  *memstore.Store[*queueData]
	logs    topicLogs
	subs    subscriptions
	schemas *memstore.Store[*schemaState]
	// schemaUse is held for writing while a schema is deleted, so no topic
	// takes it up meanwhile.
	schemaUse  sync.RWMutex
	opts       *config.Options
	mu         sync.RWMutex
	triggers   map[string]FunctionTrigger // subscriptionURL -> trigger
	monitoring mondriver.Monitoring

	// wire is the REST handler, which keeps the Pub/Sub snapshots and delivers
	// to push endpoints and triggers. Snapshot and Restore carry its state.
	// pendingWire holds restored wire state until a handler attaches.
	wire        WireState
	pendingWire json.RawMessage
}

// WireState is implemented by the Pub/Sub REST handler so the provider snapshot
// includes the handler-held native state.
type WireState interface {
	ExportWire() (json.RawMessage, error)
	ImportWire(data json.RawMessage) error
	// DeliverAdded delivers messages the provider added to a topic's log to the
	// topic's push subscriptions, triggers and functions.
	DeliverAdded(ctx context.Context, project, topic string, added *driver.PubSubTopicLog)
}

// Close stops the background work of the attached handler, such as Eventarc
// trigger deliveries, when this state is replaced or shut down.
func (m *Mock) Close() error {
	m.mu.RLock()
	c, ok := m.wire.(io.Closer)
	m.mu.RUnlock()

	if !ok {
		return nil
	}

	return c.Close()
}

// AttachWireState registers the handler whose native state Snapshot and Restore
// carry. Wire state restored before the handler attached is handed over now.
func (m *Mock) AttachWireState(ws WireState) error {
	m.mu.Lock()
	m.wire = ws
	pending := m.pendingWire
	m.pendingWire = nil
	m.mu.Unlock()

	if len(pending) == 0 {
		return nil
	}

	return ws.ImportWire(pending)
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		{
			Namespace:  "pubsub.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       metricUnit(metricName),
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	})
}

// metricUnit is the Cloud Monitoring unit of a Pub/Sub metric. topic/byte_cost
// is in bytes ("By"). The operation and message counts are unit "1".
func metricUnit(name string) string {
	if name == "topic/byte_cost" {
		return "By"
	}

	return "1"
}

// New creates a new Pub/Sub mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		queues:   memstore.New[*queueData](),
		logs:     topicLogs{logs: make(map[string]*topicLog)},
		subs:     subscriptions{byKey: make(map[string]*subscriptionState)},
		schemas:  memstore.New[*schemaState](),
		opts:     opts,
		triggers: make(map[string]FunctionTrigger),
	}
}

// SetTrigger registers a Cloud Function trigger for a subscription.
func (m *Mock) SetTrigger(queueURL string, fn FunctionTrigger) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.triggers[queueURL] = fn
}

// RemoveTrigger removes a Cloud Function trigger from a subscription.
func (m *Mock) RemoveTrigger(queueURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.triggers, queueURL)
}

// CreateQueue creates a new Pub/Sub topic and subscription pair.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateQueue(ctx context.Context, cfg driver.QueueConfig) (*driver.QueueInfo, error) {
	qd, err := m.createQueue(ctx, &cfg, &topicState{})
	if err != nil {
		return nil, err
	}

	info := qd.queueInfo()

	return &info, nil
}

func (m *Mock) createQueue(ctx context.Context, cfg *driver.QueueConfig, topic *topicState) (*queueData, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "topic name is required")
	}

	if cfg.FIFO && !strings.HasSuffix(cfg.Name, ".fifo") {
		return nil, cerrors.New(cerrors.InvalidArgument, "FIFO topic name must end with .fifo")
	}

	project := m.project(ctx)
	url := topicURL(project, cfg.Name)
	arn := idgen.GCPID(project, "topics", cfg.Name)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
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
	}

	state := *topic
	state.Settings.Labels = tags

	now := m.opts.Clock.Now()

	qd := &queueData{
		info:              info,
		delaySeconds:      cfg.DelaySeconds,
		visibilityTimeout: visibilityTimeout,
		maxMessageSize:    cfg.MaxMessageSize,
		messageRetention:  cfg.MessageRetention,
		createdAt:         now,
		lastModifiedAt:    now,
		dlqConfig:         cfg.DeadLetterQueue,
		topic:             memstore.NewCell(state),
		rt:                memstore.NewCell(queueRuntime{}),
	}

	// Clone cuts the tie to the caller's dead-letter config.
	qd = qd.Clone()

	if !m.queues.SetIfAbsent(url, qd) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "topic %q already exists", cfg.Name)
	}

	return qd, nil
}

// queueInfo is a copy of the queue's info with the topic's labels as its tags.
func (qd *queueData) queueInfo() driver.QueueInfo {
	info := qd.info
	info.Tags = maps.Clone(qd.topic.Load().Settings.Labels)

	return info
}

// DeleteQueue deletes a Pub/Sub topic and subscription pair by URL.
func (m *Mock) DeleteQueue(_ context.Context, url string) error {
	if !m.deleteQueue(url) {
		return cerrors.Newf(cerrors.NotFound, "topic %q not found", url)
	}

	return nil
}

// deleteQueue deletes a topic and ends its subscriptions. It reports whether
// the topic existed.
func (m *Mock) deleteQueue(url string) bool {
	if !m.queues.Delete(url) {
		return false
	}

	m.orphanSubscriptions(scope.Key(scope.FromPath(url), shortName(url)))

	return true
}

// GetQueueInfo retrieves information about a Pub/Sub topic/subscription by URL.
func (m *Mock) GetQueueInfo(_ context.Context, url string) (*driver.QueueInfo, error) {
	qd, ok := m.queues.Get(url)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "topic %q not found", url)
	}

	info := qd.queueInfo()
	info.ApproxMessageCount, _ = countMessages(qd.rt.Load().messages, m.opts.Clock.Now())

	return &info, nil
}

// ListQueues returns the request project's topics whose names match the given
// prefix, or every project's under scope.AllProjects. If prefix is
// empty, all of them are returned.
func (m *Mock) ListQueues(ctx context.Context, prefix string) ([]driver.QueueInfo, error) {
	all := m.queues.All()
	project := scope.ProjectOr(ctx, m.opts.ProjectID)
	every := scope.IsAllProjects(ctx)

	results := make([]driver.QueueInfo, 0, len(all))

	for _, qd := range all {
		if !every && scope.FromPath(qd.info.URL) != project {
			continue
		}

		if prefix == "" || strings.HasPrefix(qd.info.Name, prefix) {
			results = append(results, qd.queueInfo())
		}
	}

	return results, nil
}

// SendMessage publishes a message to the specified Pub/Sub topic.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) SendMessage(ctx context.Context, input driver.SendMessageInput) (*driver.SendMessageOutput, error) {
	qd, ok := m.queues.Get(input.QueueURL)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "topic %q not found", input.QueueURL)
	}

	if err := validateFIFORequirements(qd, &input); err != nil {
		return nil, err
	}

	attrs := make(map[string]string, len(input.Attributes))
	for k, v := range input.Attributes {
		attrs[k] = v
	}

	msgID, sent := m.enqueue(qd, &input, attrs)
	if !sent {
		return &driver.SendMessageOutput{MessageID: msgID}, nil
	}

	// Fire Cloud Function trigger if registered.
	m.mu.RLock()
	trigger := m.triggers[input.QueueURL]
	m.mu.RUnlock()

	if trigger != nil {
		triggerMsg := driver.Message{
			MessageID:  msgID,
			Body:       input.Body,
			Attributes: maps.Clone(attrs),
			GroupID:    input.GroupID,
		}

		trigger(input.QueueURL, triggerMsg)
	}

	dims := map[string]string{"topic_id": qd.info.Name}
	m.emitMetric(ctx, "topic/send_message_operation_count", 1, dims)
	m.emitMetric(ctx, "topic/byte_cost", float64(len(input.Body)), dims)

	return &driver.SendMessageOutput{
		MessageID: msgID,
	}, nil
}

// enqueue adds the message to the queue and returns its id. When the same
// DeduplicationID was sent within the last 5 minutes it adds nothing and
// returns the id of that message and false.
func (m *Mock) enqueue(qd *queueData, input *driver.SendMessageInput, attrs map[string]string) (id string, sent bool) {
	now := m.opts.Clock.Now()

	delaySeconds := input.DelaySeconds
	if delaySeconds == 0 {
		delaySeconds = qd.delaySeconds
	}

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		if existingID, found := findDuplicate(qd, r, input, now); found {
			id = existingID

			return nil
		}

		id, sent = idgen.GenerateID("msg-"), true

		r.messages = append(r.messages, &pubsubMessage{
			ID:              id,
			Body:            input.Body,
			GroupID:         input.GroupID,
			DeduplicationID: input.DeduplicationID,
			Attributes:      attrs,
			VisibleAt:       now.Add(time.Duration(delaySeconds) * time.Second),
			SentAt:          now,
		})

		if qd.info.FIFO && input.DeduplicationID != "" {
			seen := make(map[string]time.Time, len(r.deduplicationIndex)+1)
			maps.Copy(seen, r.deduplicationIndex)
			seen[input.DeduplicationID] = now
			r.deduplicationIndex = seen
		}

		return nil
	})

	return id, sent
}

func validateFIFORequirements(qd *queueData, input *driver.SendMessageInput) error {
	if !qd.info.FIFO {
		return nil
	}

	if input.GroupID == "" {
		return cerrors.New(cerrors.InvalidArgument, "GroupID (ordering key) is required for FIFO topics")
	}

	if input.DeduplicationID == "" {
		return cerrors.New(cerrors.InvalidArgument, "DeduplicationID is required for FIFO topics")
	}

	return nil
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

// ReceiveMessages pulls messages from the specified Pub/Sub subscription.
// Returns messages where VisibleAt <= now, and sets a new VisibleAt based on the ack deadline (visibility timeout).
func (m *Mock) ReceiveMessages(ctx context.Context, input driver.ReceiveMessageInput) ([]driver.Message, error) {
	return m.receive(ctx, input.QueueURL, input.MaxMessages, input.VisibilityTimeout)
}

// receive takes up to maxMessages visible messages off the queue at url and
// hides each for visibilityTimeout seconds, the queue's own timeout when 0.
func (m *Mock) receive(ctx context.Context, url string, maxMessages, visibilityTimeout int) ([]driver.Message, error) {
	qd, ok := m.queues.Get(url)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "topic %q not found", url)
	}

	if visibilityTimeout == 0 {
		visibilityTimeout = qd.visibilityTimeout
	}

	var (
		results []driver.Message
		toDLQ   []*pubsubMessage
	)

	now := m.opts.Clock.Now()

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		results, toDLQ = collectVisibleMessages(qd, r, clampMaxMessages(maxMessages), visibilityTimeout, now)

		return nil
	})

	m.moveToDLQ(qd, toDLQ)

	dims := map[string]string{"subscription_id": qd.info.Name}
	m.emitMetric(ctx, "subscription/pull_message_operation_count", 1, dims)
	m.emitMetric(ctx, "subscription/delivered_message_count", float64(len(results)), dims)

	return results, nil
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

// collectVisibleMessages gathers up to maxMessages visible messages. It takes
// the ones past the delivery limit off the queue and returns them, so the
// caller can move them to the dead-letter queue.
func collectVisibleMessages(
	qd *queueData, r *queueRuntime, maxMessages, visibilityTimeout int, now time.Time,
) (messages []driver.Message, toDLQ []*pubsubMessage) {
	messages = []driver.Message{}
	r.messages = slices.Clone(r.messages)
	kept := r.messages[:0]

	for i, msg := range r.messages {
		if len(messages) >= maxMessages || msg.VisibleAt.After(now) {
			kept = append(kept, msg)

			continue
		}

		if qd.dlqConfig != nil && qd.dlqConfig.MaxReceiveCount > 0 && msg.ReceiveCount >= qd.dlqConfig.MaxReceiveCount {
			toDLQ = append(toDLQ, msg)

			continue
		}

		kept = append(kept, r.updateMessage(i, func(c *pubsubMessage) {
			c.ReceiveCount++
			messages = append(messages, buildReceivedMessage(c, visibilityTimeout, now))
		}))
	}

	r.messages = kept

	return messages, toDLQ
}

func buildReceivedMessage(msg *pubsubMessage, visibilityTimeout int, now time.Time) driver.Message {
	// Generate a new receipt handle (ack ID) for this pull.
	receiptHandle := idgen.GenerateID("ack-")
	msg.ReceiptHandle = receiptHandle
	msg.VisibleAt = now.Add(time.Duration(visibilityTimeout) * time.Second)

	attrs := make(map[string]string, len(msg.Attributes))
	for k, v := range msg.Attributes {
		attrs[k] = v
	}

	return driver.Message{
		MessageID:     msg.ID,
		ReceiptHandle: receiptHandle,
		Body:          msg.Body,
		Attributes:    attrs,
		GroupID:       msg.GroupID,
	}
}

// moveToDLQ adds messages taken off qd to its dead-letter queue. The caller has
// released qd's runtime lock.
func (m *Mock) moveToDLQ(qd *queueData, msgs []*pubsubMessage) {
	if len(msgs) == 0 {
		return
	}

	dlq, ok := m.queues.Get(qd.dlqConfig.TargetQueueURL)
	if !ok {
		return
	}

	now := m.opts.Clock.Now()

	_ = dlq.rt.Mutate(func(r *queueRuntime) error {
		for _, msg := range msgs {
			r.messages = append(r.messages, &pubsubMessage{
				ID:         msg.ID,
				Body:       msg.Body,
				GroupID:    msg.GroupID,
				Attributes: msg.Attributes,
				VisibleAt:  now,
				SentAt:     now,
			})
		}

		return nil
	})
}

// DeleteMessage acknowledges and removes a message from the subscription using its ack ID (receipt handle).
func (m *Mock) DeleteMessage(ctx context.Context, queueURL, receiptHandle string) error {
	name, err := m.settle(queueURL, receiptHandle, func(r *queueRuntime, i int) {
		r.messages = slices.Delete(r.messages, i, i+1)
	})
	if err != nil {
		return err
	}

	m.emitMetric(ctx, "subscription/ack_message_operation_count", 1, map[string]string{"subscription_id": name})

	return nil
}

// ChangeVisibility modifies the ack deadline (visibility timeout) of a message in the subscription.
func (m *Mock) ChangeVisibility(_ context.Context, queueURL, receiptHandle string, timeout int) error {
	_, err := m.settle(queueURL, receiptHandle, func(r *queueRuntime, i int) {
		r.updateMessage(i, func(msg *pubsubMessage) {
			msg.VisibleAt = m.opts.Clock.Now().Add(time.Duration(timeout) * time.Second)
		})
	})

	return err
}

// settle runs fn on the message receiptHandle was issued for, with a private
// message slice, and returns the queue's name.
func (m *Mock) settle(url, receiptHandle string, fn func(r *queueRuntime, i int)) (string, error) {
	qd, ok := m.queues.Get(url)
	if !ok {
		return "", cerrors.Newf(cerrors.NotFound, "topic %q not found", url)
	}

	return qd.info.Name, qd.rt.Mutate(func(r *queueRuntime) error {
		i := slices.IndexFunc(r.messages, func(msg *pubsubMessage) bool { return msg.ReceiptHandle == receiptHandle })
		if i < 0 {
			return cerrors.Newf(cerrors.NotFound, "message with ack ID %q not found", receiptHandle)
		}

		r.messages = slices.Clone(r.messages)
		fn(r, i)

		return nil
	})
}

// SendMessageBatch publishes up to 10 messages to the specified Pub/Sub topic.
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

// DeleteMessageBatch deletes up to 10 messages from the specified Pub/Sub subscription.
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

// ReceiveMessagesWithOptions pulls messages with configurable options.
func (m *Mock) ReceiveMessagesWithOptions(
	ctx context.Context, queue string, opts driver.ReceiveOptions,
) ([]driver.Message, error) {
	return m.receive(ctx, queue, opts.MaxMessages, opts.VisibilityTimeout)
}

// GetQueueAttributes returns detailed attributes of the specified topic/subscription.
func (m *Mock) GetQueueAttributes(
	_ context.Context, queue string,
) (*driver.QueueAttributes, error) {
	qd, ok := m.queues.Get(queue)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "topic %q not found", queue)
	}

	visible, notVisible := countMessages(qd.rt.Load().messages, m.opts.Clock.Now())

	return &driver.QueueAttributes{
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

// SetQueueAttributes updates the attributes of the specified topic/subscription.
func (m *Mock) SetQueueAttributes(
	_ context.Context, queue string, attrs map[string]int,
) error {
	return m.editQueue(queue, func(qd *queueData) { applyQueueAttributes(qd, attrs) })
}

// editQueue changes the configuration of the queue at url and stamps the change.
func (m *Mock) editQueue(url string, fn func(*queueData)) error {
	found, _ := m.queues.Mutate(url, func(p **queueData) error {
		fn(*p)
		(*p).lastModifiedAt = m.opts.Clock.Now()

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "topic %q not found", url)
	}

	return nil
}

func applyQueueAttributes(qd *queueData, attrs map[string]int) {
	if v, ok := attrs["DelaySeconds"]; ok {
		qd.delaySeconds = v
	}

	if v, ok := attrs["VisibilityTimeout"]; ok {
		qd.visibilityTimeout = v
	}

	if v, ok := attrs["MaximumMessageSize"]; ok {
		qd.maxMessageSize = v
	}

	if v, ok := attrs["MessageRetentionPeriod"]; ok {
		qd.messageRetention = v
	}
}

// PurgeQueue removes all messages from the specified topic/subscription.
func (m *Mock) PurgeQueue(_ context.Context, queue string) error {
	return m.editQueue(queue, func(qd *queueData) {
		_ = qd.rt.Mutate(func(r *queueRuntime) error {
			r.messages = nil

			return nil
		})
	})
}

func countMessages(messages []*pubsubMessage, now time.Time) (visible, notVisible int) {
	for _, msg := range messages {
		if msg.VisibleAt.After(now) {
			notVisible++
		} else {
			visible++
		}
	}

	return visible, notVisible
}

// Clock is the configured time source. The REST handler shares it for the
// lifetime of snapshots and the retries of triggers.
func (m *Mock) Clock() config.Clock {
	return m.opts.Clock
}

// Tick forwards the messages whose last delivery attempt lapsed by now to their
// dead letter topics, and runs the attached handler's trigger retries.
func (m *Mock) Tick(ctx context.Context, now time.Time) bool {
	lapsed := m.expireLeases(ctx, now)

	m.mu.RLock()
	t, ok := m.wire.(config.Tickable)
	m.mu.RUnlock()

	return (ok && t.Tick(ctx, now)) || lapsed
}
