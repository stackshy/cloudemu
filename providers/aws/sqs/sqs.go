// Package sqs provides an in-memory mock implementation of AWS Simple Queue Service.
package sqs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Compile-time check that Mock implements driver.MessageQueue.
var (
	_ driver.MessageQueue           = (*Mock)(nil)
	_ driver.QueueURLGetter         = (*Mock)(nil)
	_ driver.BatchVisibilityChanger = (*Mock)(nil)
	_ driver.SQSTagger              = (*Mock)(nil)
	_ driver.SQSAttributeSetter     = (*Mock)(nil)
	_ driver.DeadLetterSourceLister = (*Mock)(nil)
	_ driver.SQSPermissions         = (*Mock)(nil)
	_ driver.MessageMover           = (*Mock)(nil)
)

const (
	defaultVisibilityTimeout    = 30
	defaultMaxMessageSize       = 1048576
	legacyDefaultMaxMessageSize = 262144
	defaultMessageRetention     = 345600
	defaultKmsDataKeyReuse      = 300
	dedupScopeQueue             = "queue"
	fifoThroughputPerQueue      = "perQueue"
	attrTrue                    = "true"
	maxReceiveMessages          = 10
	deduplicationWindow         = 5 * time.Minute
	maxReceiveWaitSeconds       = 20
	longPollInterval            = 50 * time.Millisecond
	maxBatchRequestBytes        = 1048576
)

// sqsMessage represents an internal message stored in a queue.
type sqsMessage struct {
	ID                string
	Body              string
	GroupID           string
	DeduplicationID   string
	Attributes        map[string]string
	MessageAttributes map[string]driver.MessageAttributeValue
	SystemAttributes  map[string]string
	SenderID          string
	SequenceNumber    string
	ReceiptHandle     string
	VisibleAt         time.Time
	SentAt            time.Time
	FirstReceivedAt   time.Time
	ReceiveCount      int
	// sourceQueueURL records the queue a message was redriven from when it lands
	// in a DLQ, so a DLQ redrive (StartMessageMoveTask without a DestinationArn)
	// can return it to its original source.
	sourceQueueURL string
}

// queueData holds the internal state of a single SQS queue.
type queueData struct {
	info driver.QueueInfo

	delaySeconds       int
	visibilityTimeout  int
	maxMessageSize     int
	messageRetention   int
	receiveWaitTime    int
	contentBasedDedup  bool
	redrivePolicy      string
	redriveAllowPolicy string
	policy             string
	kmsMasterKeyID     string
	kmsDataKeyReuse    int
	sqsManagedSSE      bool
	deduplicationScope string
	fifoThroughputLim  string
	createdAt          time.Time
	lastModifiedAt     time.Time
	dlqConfig          *driver.DeadLetterConfig

	// rt holds the state that changes with message traffic. It locks itself,
	// so a send or receive does not copy the queue's configuration.
	rt *memstore.Cell[queueRuntime] //clonegen:share
}

// queueRuntime is the part of a queue that changes on every send and receive.
type queueRuntime struct {
	// messages is copy-on-write: a writer that removes, reorders or changes
	// messages works on its own slice (ownMessages) and replaces each message
	// it changes (updateMessage); appendMessage writes past the length every
	// published copy sees. So clones share it.
	messages []*sqsMessage //clonegen:share
	// deduplicationIndex is copy-on-write like messages.
	deduplicationIndex map[string]time.Time //clonegen:share
	seqCounter         uint64

	// lastAccessed is the provider-clock time of the last action on the
	// queue. With the message count it decides whether the queue is active
	// and so publishes its CloudWatch gauges (see metrics.go).
	lastAccessed time.Time
	// lastSampleAt is when the gauges were last published.
	lastSampleAt time.Time
}

// newQueueRuntime returns the runtime state of a queue last used at now.
func newQueueRuntime(now time.Time, counted memstore.Option) *memstore.Cell[queueRuntime] {
	return memstore.NewCell(queueRuntime{deduplicationIndex: map[string]time.Time{}, lastAccessed: now.UTC()}, counted)
}

// ownMessages gives r a private message slice, so the caller may reorder or
// replace entries without touching a clone that shares the old one.
func (r *queueRuntime) ownMessages() {
	r.messages = slices.Clone(r.messages)
}

// updateMessage replaces message i with a copy changed by fn and returns the
// copy. The caller has called ownMessages.
func (r *queueRuntime) updateMessage(i int, fn func(*sqsMessage)) *sqsMessage {
	c := *r.messages[i]
	fn(&c)
	r.messages[i] = &c

	return &c
}

// appendMessage adds msg at the end of the queue.
func (r *queueRuntime) appendMessage(msg *sqsMessage) {
	r.messages = append(r.messages, msg)
}

// messageIndex returns the position of the message with id, or -1.
func (r *queueRuntime) messageIndex(id string) int {
	return slices.IndexFunc(r.messages, func(msg *sqsMessage) bool { return msg.ID == id })
}

// removeMessage drops message i. The caller has called ownMessages.
func (r *queueRuntime) removeMessage(i int) {
	r.messages = slices.Delete(r.messages, i, i+1)
}

// EventSourceInvoker delivers an SQS event-source-mapping batch to whatever
// Lambda ESM(s) target the queue identified by eventSourceARN. delivered
// reports whether any enabled mapping actually targeted the queue at all —
// with none configured, SendMessage must leave the message queued rather than
// treat "nothing happened" as a processed batch. err reports a targeted
// mapping's handler failure, so the caller can decide whether to delete the
// message (success) or leave it for redrive (failure). The Lambda mock
// satisfies it, enabling real SQS -> Lambda invocation (mirroring the
// DynamoDB Streams -> Lambda StreamEventInvoker wiring).
type EventSourceInvoker interface {
	DeliverEventSourceBatch(ctx context.Context, eventSourceARN string, payload []byte) (delivered bool, err error)
}

// Mock is an in-memory mock implementation of the AWS SQS service.
type Mock struct {
	queues *memstore.Store[*queueData]
	// active holds the URLs of the queues Tick samples (see metrics.go).
	active     *memstore.Store[struct{}]
	moveTasks  *memstore.Store[*moveTask]
	opts       *config.Options
	mu         sync.RWMutex
	esmInvoker EventSourceInvoker
	monitoring mondriver.Monitoring
	policyEval atomic.Pointer[PolicyEvaluator]

	writes *memstore.Counter // of the whole state, for Generation
}

// accountARNPart is the 1-based index of the account id in a colon-split ARN
// (arn:aws:sns:region:account:name).
const accountARNPart = 5

// PolicyEvaluator evaluates a resource-based policy for a call made by an AWS
// service principal. The IAM mock satisfies it.
type PolicyEvaluator interface {
	EvaluateServicePolicy(
		ctx context.Context, policy, service, action, resource string, cctx map[string]string,
	) (allow, deny bool)
}

// SetPolicyEvaluator wires the evaluator used to enforce queue policies on
// service deliveries under EnforceAuth. With EnforceAuth on and no evaluator
// set, service deliveries are denied (fail closed).
func (m *Mock) SetPolicyEvaluator(e PolicyEvaluator) {
	m.policyEval.Store(&e)
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, unit string, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: metricsNamespace, MetricName: metricName, Value: value, Unit: unit,
		Dimensions: dims, Timestamp: m.opts.Clock.Now(),
	}})
}

// New creates a new SQS mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		queues:    memstore.New[*queueData](counted),
		active:    memstore.New[struct{}](), // not saved, so it does not count
		moveTasks: memstore.New[*moveTask](counted),
		opts:      opts,
	}
}

// SetEventSourceInvoker wires the Lambda backend so a message sent to a queue
// invokes the queue's Lambda event-source-mapping target(s).
func (m *Mock) SetEventSourceInvoker(i EventSourceInvoker) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.esmInvoker = i
}

// DeliverExternal enqueues body into the queue identified by ARN. It is used
// for cross-service delivery such as SNS -> SQS and EventBridge -> SQS, where
// the source only knows the target queue's ARN. Returns NotFound if no queue
// matches the ARN.
func (m *Mock) DeliverExternal(ctx context.Context, queueARN, body string) error {
	return m.DeliverExternalFIFO(ctx, queueARN, body, "", "")
}

// DeliverExternalFIFO is DeliverExternal carrying the FIFO MessageGroupId /
// MessageDeduplicationId. A FIFO queue rejects a send without a MessageGroupId,
// so an SNS FIFO topic fanning out to a FIFO SQS queue must pass the group id
// through; groupID/dedupID are empty for standard delivery.
func (m *Mock) DeliverExternalFIFO(ctx context.Context, queueARN, body, groupID, dedupID string) error {
	url, _, err := m.queueByARN(queueARN)
	if err != nil {
		return err
	}

	return m.sendExternal(ctx, url, body, groupID, dedupID, nil)
}

// DeliverFromService is DeliverExternalFIFO for a message an AWS service
// (service, e.g. "sns.amazonaws.com") sends on behalf of sourceARN. Under
// EnforceAuth the queue's resource policy must allow sqs:SendMessage for that
// service principal, as in real SQS, otherwise the message is dropped with
// PermissionDenied. Without EnforceAuth no policy is consulted. attrs, when
// non-nil, become the delivered message's SQS message attributes (SNS raw
// message delivery).
func (m *Mock) DeliverFromService(
	ctx context.Context, queueARN, body, groupID, dedupID, service, sourceARN string,
	attrs map[string]driver.MessageAttributeValue,
) error {
	url, policy, err := m.queueByARN(queueARN)
	if err != nil {
		return err
	}

	if m.opts.EnforceAuth {
		if err := m.authorizeService(ctx, queueARN, policy, service, sourceARN); err != nil {
			return err
		}
	}

	return m.sendExternal(ctx, url, body, groupID, dedupID, attrs)
}

// authorizeService checks the queue policy for a service-principal send. A
// missing evaluator fails closed.
func (m *Mock) authorizeService(ctx context.Context, queueARN, policy, service, sourceARN string) error {
	denied := errors.Newf(errors.PermissionDenied, "%s is not authorized to perform sqs:SendMessage on %s", service, queueARN)

	ev := m.policyEval.Load()
	if ev == nil || policy == "" {
		return denied
	}

	cctx := map[string]string{"aws:SourceArn": sourceARN}
	if parts := strings.Split(sourceARN, ":"); len(parts) > accountARNPart {
		cctx["aws:SourceAccount"] = parts[accountARNPart-1]
	}

	allow, deny := (*ev).EvaluateServicePolicy(ctx, policy, service, "sqs:SendMessage", queueARN, cctx)
	if deny || !allow {
		return denied
	}

	return nil
}

// queueByARN returns the queue URL and stored resource policy for an ARN.
func (m *Mock) queueByARN(queueARN string) (url, policy string, err error) {
	for _, qd := range m.queues.SortedValues() {
		if qd.info.ARN == queueARN {
			return qd.info.URL, qd.policy, nil
		}
	}

	return "", "", errors.Newf(errors.NotFound, "no queue found for arn %q", queueARN)
}

func (m *Mock) sendExternal(
	ctx context.Context, url, body, groupID, dedupID string, attrs map[string]driver.MessageAttributeValue,
) error {
	_, err := m.SendMessage(ctx, driver.SendMessageInput{
		QueueURL:          url,
		Body:              body,
		GroupID:           groupID,
		DeduplicationID:   dedupID,
		MessageAttributes: attrs,
	})

	return err
}

// CreateQueue creates a new SQS queue.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateQueue(_ context.Context, cfg driver.QueueConfig) (*driver.QueueInfo, error) {
	if err := validateQueueAttributes(cfg.Attributes, queueAttrOpCreate, cfg.FIFO); err != nil {
		return nil, err
	}

	if err := validateQueueName(cfg.Name, cfg.FIFO); err != nil {
		return nil, err
	}

	region := m.opts.Region
	url := fmt.Sprintf("https://%s/%s/%s", queueHost(region), m.opts.AccountID, cfg.Name)
	arn := idgen.AWSARN("sqs", region, m.opts.AccountID, cfg.Name)

	// CreateQueue is idempotent: re-creating an existing queue with the exact
	// same attributes returns the existing URL. QueueNameExists is returned only
	// when the incoming attributes differ from the stored ones.
	if existing, ok := m.accessQueue(url); ok {
		if sameQueueConfig(existing, &cfg) {
			result := existing.info
			return &result, nil
		}

		return nil, errors.Newf(errors.AlreadyExists, "queue %q already exists", cfg.Name)
	}

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	maxMessageSize, messageRetention := queueSizeDefaults(&cfg)
	visibilityTimeout := resolveVisibilityTimeout(&cfg)

	info := driver.QueueInfo{
		URL:                url,
		ARN:                arn,
		Name:               cfg.Name,
		FIFO:               cfg.FIFO,
		ApproxMessageCount: 0,
		Tags:               tags,
	}

	now := m.opts.Clock.Now()

	qd := &queueData{
		info:               info,
		rt:                 newQueueRuntime(now, memstore.WithCounter(m.writes)),
		delaySeconds:       cfg.DelaySeconds,
		visibilityTimeout:  visibilityTimeout,
		maxMessageSize:     maxMessageSize,
		messageRetention:   messageRetention,
		receiveWaitTime:    cfg.ReceiveMessageWaitTimeSeconds,
		contentBasedDedup:  cfg.ContentBasedDeduplication,
		policy:             cfg.Policy,
		kmsMasterKeyID:     cfg.KmsMasterKeyID,
		kmsDataKeyReuse:    resolveKmsDataKeyReuse(&cfg),
		sqsManagedSSE:      cfg.SqsManagedSseEnabled && cfg.KmsMasterKeyID == "",
		deduplicationScope: resolveDedupScope(&cfg),
		fifoThroughputLim:  resolveFifoThroughputLimit(&cfg),
		createdAt:          now,
		lastModifiedAt:     now,
		dlqConfig:          cfg.DeadLetterQueue,
		redriveAllowPolicy: cfg.RedriveAllowPolicy,
	}

	if cfg.RedrivePolicy != "" {
		qd.redrivePolicy = cfg.RedrivePolicy

		if dlq := m.parseRedrivePolicy(cfg.RedrivePolicy); dlq != nil {
			qd.dlqConfig = dlq
		}
	}

	m.queues.Set(url, qd)
	m.markActive(url)

	result := info

	return &result, nil
}

// resolveVisibilityTimeout applies the SQS default of 30 only when the timeout
// was left unset. An explicit 0 (VisibilityTimeoutSet, which the wire handler
// derives from attribute presence) round-trips unchanged; the typed Go API,
// which cannot express an explicit 0 through a plain int, treats 0 as unset.
func resolveVisibilityTimeout(cfg *driver.QueueConfig) int {
	if cfg.VisibilityTimeout == 0 && !cfg.VisibilityTimeoutSet {
		return defaultVisibilityTimeout
	}

	return cfg.VisibilityTimeout
}

// queueSizeDefaults resolves the numeric size attributes that have no valid
// zero value, applying SQS defaults for any left at zero.
func queueSizeDefaults(cfg *driver.QueueConfig) (maxSize, retention int) {
	maxSize = cfg.MaxMessageSize
	if maxSize == 0 {
		maxSize = defaultMaxMessageSize
	}

	retention = cfg.MessageRetention
	if retention == 0 {
		retention = defaultMessageRetention
	}

	return maxSize, retention
}

// resolveKmsDataKeyReuse applies the SQS default of 300 when the data-key reuse
// period was left unset.
func resolveKmsDataKeyReuse(cfg *driver.QueueConfig) int {
	if cfg.KmsDataKeyReusePeriodSeconds == 0 {
		return defaultKmsDataKeyReuse
	}

	return cfg.KmsDataKeyReusePeriodSeconds
}

// resolveDedupScope applies the FIFO default DeduplicationScope of "queue".
// It is meaningful only for FIFO queues; a standard queue stores "".
func resolveDedupScope(cfg *driver.QueueConfig) string {
	if !cfg.FIFO {
		return ""
	}

	if cfg.DeduplicationScope == "" {
		return dedupScopeQueue
	}

	return cfg.DeduplicationScope
}

// resolveFifoThroughputLimit applies the FIFO default FifoThroughputLimit of
// "perQueue". It is meaningful only for FIFO queues; a standard queue stores "".
func resolveFifoThroughputLimit(cfg *driver.QueueConfig) string {
	if !cfg.FIFO {
		return ""
	}

	if cfg.FifoThroughputLimit == "" {
		return fifoThroughputPerQueue
	}

	return cfg.FifoThroughputLimit
}

// sameQueueConfig reports whether an existing queue's stored attributes match
// the incoming CreateQueue config, which is what makes CreateQueue idempotent
// (identical re-create returns the existing URL). The sole compatibility
// exception treats an omitted maximum size as matching the legacy 256 KiB
// default so queues restored from older snapshots remain re-creatable by name.
func sameQueueConfig(existing *queueData, cfg *driver.QueueConfig) bool {
	maxSize, retention := queueSizeDefaults(cfg)
	maxSizeMatches := existing.maxMessageSize == maxSize ||
		(cfg.MaxMessageSize == 0 && existing.maxMessageSize == legacyDefaultMaxMessageSize)

	return existing.info.FIFO == cfg.FIFO &&
		existing.visibilityTimeout == resolveVisibilityTimeout(cfg) &&
		maxSizeMatches &&
		existing.messageRetention == retention &&
		existing.delaySeconds == cfg.DelaySeconds &&
		existing.receiveWaitTime == cfg.ReceiveMessageWaitTimeSeconds &&
		existing.contentBasedDedup == cfg.ContentBasedDeduplication &&
		samePolicyConfig(existing, cfg) &&
		sameSSEConfig(existing, cfg) &&
		sameFIFOConfig(existing, cfg)
}

// samePolicyConfig reports whether the redrive and access-policy documents on an
// existing queue match the requested configuration.
func samePolicyConfig(existing *queueData, cfg *driver.QueueConfig) bool {
	return existing.redrivePolicy == cfg.RedrivePolicy &&
		existing.redriveAllowPolicy == cfg.RedriveAllowPolicy &&
		existing.policy == cfg.Policy
}

// sameSSEConfig reports whether the server-side encryption settings on an
// existing queue match the requested configuration. The caller must hold
// existing.mu.
func sameSSEConfig(existing *queueData, cfg *driver.QueueConfig) bool {
	return existing.kmsMasterKeyID == cfg.KmsMasterKeyID &&
		existing.kmsDataKeyReuse == resolveKmsDataKeyReuse(cfg) &&
		existing.sqsManagedSSE == (cfg.SqsManagedSseEnabled && cfg.KmsMasterKeyID == "")
}

// sameFIFOConfig reports whether the FIFO deduplication scope and throughput
// limit on an existing queue match the requested configuration. The caller must
// hold existing.mu.
func sameFIFOConfig(existing *queueData, cfg *driver.QueueConfig) bool {
	return existing.deduplicationScope == resolveDedupScope(cfg) &&
		existing.fifoThroughputLim == resolveFifoThroughputLimit(cfg)
}

// parseRedrivePolicy resolves an SQS RedrivePolicy JSON document into a
// DeadLetterConfig, converting the target DLQ ARN into its queue URL so that
// redrive delivery can locate the queue. Returns nil if the policy is malformed
// or the target queue is unknown.
func (m *Mock) parseRedrivePolicy(raw string) *driver.DeadLetterConfig {
	var doc struct {
		DeadLetterTargetArn string      `json:"deadLetterTargetArn"`
		MaxReceiveCount     json.Number `json:"maxReceiveCount"`
	}

	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil
	}

	if doc.DeadLetterTargetArn == "" {
		return nil
	}

	maxReceive, err := doc.MaxReceiveCount.Int64()
	if err != nil {
		return nil
	}

	url := m.urlForARN(doc.DeadLetterTargetArn)
	if url == "" {
		return nil
	}

	return &driver.DeadLetterConfig{TargetQueueURL: url, MaxReceiveCount: int(maxReceive)}
}

// arnRegion returns the region field of an SQS ARN
// (arn:aws:sqs:<region>:<account>:<name>), or fallback when the ARN is
// malformed. The stored queue ARN is the source of truth for a queue's region,
// so the ESM event region is derived from it rather than the configured default.
func arnRegion(arn, fallback string) string {
	const regionField, minFields = 3, 6

	parts := strings.Split(arn, ":")
	if len(parts) < minFields || parts[regionField] == "" {
		return fallback
	}

	return parts[regionField]
}

// urlForARN returns the queue URL whose ARN matches, or "" if none.
func (m *Mock) urlForARN(arn string) string {
	for _, qd := range m.queues.SortedValues() {
		if qd.info.ARN == arn {
			return qd.info.URL
		}
	}

	return ""
}

// DeleteQueue deletes an SQS queue by URL.
func (m *Mock) DeleteQueue(_ context.Context, url string) error {
	stored := m.storedURL(url)
	if !m.queues.Delete(stored) {
		return errors.Newf(errors.NotFound, "queue %q not found", url)
	}

	m.dropInactive(stored, m.opts.Clock.Now())

	return nil
}

// GetQueueInfo retrieves information about an SQS queue by URL.
func (m *Mock) GetQueueInfo(_ context.Context, url string) (*driver.QueueInfo, error) {
	qd, ok := m.accessQueue(url)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "queue %q not found", url)
	}

	// Count visible messages for the approximate message count.
	now := m.opts.Clock.Now()
	count := 0

	for _, msg := range qd.rt.Load().messages {
		if !msg.VisibleAt.After(now) {
			count++
		}
	}

	info := qd.info
	info.ApproxMessageCount = count

	return &info, nil
}

// ListQueues returns the queues whose names match the given prefix.
// If prefix is empty, every queue is returned.
func (m *Mock) ListQueues(_ context.Context, prefix string) ([]driver.QueueInfo, error) {
	all := m.queues.All()

	results := make([]driver.QueueInfo, 0, len(all))

	for _, qd := range all {
		if strings.HasPrefix(qd.info.Name, prefix) {
			results = append(results, qd.info)
		}
	}

	return results, nil
}

// GetQueueURL returns the URL of the queue called name.
func (m *Mock) GetQueueURL(_ context.Context, name string) (string, error) {
	for _, qd := range m.queues.All() {
		if qd.info.Name == name {
			return qd.info.URL, nil
		}
	}

	return "", errors.New(errors.NotFound, "queue not found: "+name)
}

// SendMessage sends a message to the specified SQS queue.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) SendMessage(ctx context.Context, input driver.SendMessageInput) (*driver.SendMessageOutput, error) {
	if err := validateSystemAttributes(input.SystemAttributes); err != nil {
		return nil, err
	}

	qd, ok := m.accessQueue(input.QueueURL)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "queue %q not found", input.QueueURL)
	}

	if err := validateSendInput(qd.info.FIFO, &input); err != nil {
		return nil, err
	}

	messageSize := messageSizeBytes(input.Body, input.MessageAttributes)
	if qd.maxMessageSize > 0 && messageSize > qd.maxMessageSize {
		return nil, errors.Newf(errors.InvalidArgument,
			"One or more parameters are invalid. Reason: Message must be shorter than %d bytes.", qd.maxMessageSize)
	}

	input.DeduplicationID = effectiveDedupID(qd, &input)

	if err := validateFIFORequirements(qd, &input); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now()

	var (
		out       driver.SendMessageOutput
		duplicate bool
	)

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		// FIFO deduplication: check if same DeduplicationID was sent within 5-min window.
		if existingID, found := findDuplicate(qd.info.FIFO, r, &input, now); found {
			out.MessageID, duplicate = existingID, true

			return nil
		}

		msg := m.buildStoredMessage(qd, r, &input, now)
		r.appendMessage(msg)

		if qd.info.FIFO && input.DeduplicationID != "" {
			index := maps.Clone(r.deduplicationIndex)
			if index == nil {
				index = map[string]time.Time{}
			}

			index[input.DeduplicationID] = now
			r.deduplicationIndex = index
		}

		out = driver.SendMessageOutput{MessageID: msg.ID, SequenceNumber: msg.SequenceNumber}

		return nil
	})

	if duplicate {
		return &out, nil
	}

	dims := map[string]string{"QueueName": qd.info.Name}
	m.emitMetric(ctx, "NumberOfMessagesSent", 1, "Count", dims)
	m.emitMetric(ctx, "SentMessageSize", float64(len(input.Body)), "Bytes", dims)

	// Deliver to any Lambda event-source-mapping targeting this queue. Runs
	// outside the queue's runtime lock so a handler that calls back into SQS
	// (SendMessage, ReceiveMessage, DeleteMessage against this or another
	// queue) never deadlocks on it.
	m.deliverToESM(ctx, qd)

	return &out, nil
}

// deliverToESM sweeps the queue for messages whose delay has elapsed and
// delivers each to the Lambda event-source-mapping(s) targeting this queue,
// mirroring real SQS ESM polling collapsed into the SendMessage call since the
// emulator has no background poller. Only messages that are visible now
// (VisibleAt <= now) are swept: a message still inside its DelaySeconds window
// is not yet visible to a poller, so it is skipped and picked up by the next
// SendMessage on this queue after its delay elapses — the same visibility gate
// the ReceiveMessages poll path applies (see collectVisibleMessages). The
// visible set is snapshotted once so the sweep is bounded regardless of a
// per-message outcome. A no-op when no invoker is wired.
//
// callerCtx is SendMessage's own context. It carries the re-entrant delivery
// depth (internal/recursionguard): a mapped handler commonly
// re-sends to the very queue that triggered it, re-entering here through the
// same synchronous call chain (SendMessage -> deliver -> Invoke -> handler ->
// SendMessage -> ...). Delivery itself is decoupled from callerCtx's
// cancellation/deadline (delivery must still complete once the SendMessage call
// has already returned).
func (m *Mock) deliverToESM(callerCtx context.Context, qd *queueData) {
	if m.esmInvoker == nil {
		return
	}

	ctx := context.WithoutCancel(callerCtx)

	now := m.opts.Clock.Now()
	messages := qd.rt.Load().messages
	pending := make([]string, 0, len(messages))

	for _, msg := range messages {
		if !msg.VisibleAt.After(now) {
			pending = append(pending, msg.ID)
		}
	}

	for _, id := range pending {
		m.deliverMessageToESM(ctx, qd, id)
	}
}

// deliverMessageToESM delivers a single already-visible message to the Lambda
// event-source-mapping(s) targeting this queue. Each pass builds a trial
// "received" view of the message (a fresh ReceiptHandle, ReceiveCount+1)
// without touching the stored message yet, and only commits that receive once
// DeliverEventSourceBatch reports delivered=true — i.e. a mapping actually
// exists for this queue's ARN. A queue with no ESM configured at all must
// therefore leave the message completely untouched, rather than have "nothing
// happened" misread as a processed batch.
//
// Once a mapping has genuinely consumed the message: on success it is
// deleted, matching "When your function successfully processes a batch,
// Lambda deletes its messages from the queue"
// (https://docs.aws.amazon.com/lambda/latest/dg/with-sqs.html). On failure it
// is left in the queue (invisible until the visibility timeout, as in real
// SQS) unless a RedrivePolicy is configured, in which case delivery retries
// in a synchronous loop until it either succeeds or exceedsMaxReceive is
// reached, at which point the same DLQ-redrive threshold ReceiveMessages
// honors (see collectVisibleMessages) moves the message to the dead-letter
// queue. ctx already carries the re-entrant delivery depth.
func (m *Mock) deliverMessageToESM(ctx context.Context, qd *queueData, id string) {
	for {
		trial, dlqMsg, ok := esmTrial(qd, id)
		if !ok {
			return
		}

		if dlqMsg != nil {
			m.moveToDLQ(qd.dlqConfig.TargetQueueURL, qd.info.URL, dlqMsg)

			return
		}

		received := buildReceivedMessage(trial, qd.visibilityTimeout, m.opts.Clock.Now())
		arn := qd.info.ARN
		region := arnRegion(arn, m.opts.Region)

		payload := driver.BuildLambdaSQSEvent(arn, region, []driver.Message{received})

		delivered, deliverErr := m.esmInvoker.DeliverEventSourceBatch(ctx, arn, payload)
		if !delivered {
			// No event-source-mapping targets this queue: the send is unaffected.
			return
		}

		if m.commitESMReceive(ctx, qd, id, trial, deliverErr) {
			return
		}
	}
}

// esmTrial builds the trial receive of message id for an event-source
// mapping. ok is false when the message is gone. A receive that would cross
// MaxReceiveCount is redirected to the DLQ without ever invoking Lambda for
// it, mirroring collectVisibleMessages (the receive that crosses the
// threshold never reaches the consumer there either): the message is removed
// and returned as dlqMsg. This can only fire once at least one earlier
// attempt in this same call has already been delivered: ReceiveCount starts
// at 0 for a freshly sent message, so its first attempt can never exceed a
// MaxReceiveCount >= 1.
func esmTrial(qd *queueData, id string) (trial, dlqMsg *sqsMessage, ok bool) {
	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		i := r.messageIndex(id)
		if i < 0 {
			return nil
		}

		ok = true
		t := *r.messages[i]
		t.ReceiveCount++

		if exceedsMaxReceive(qd, &t) {
			r.ownMessages()
			r.removeMessage(i)

			dlqMsg = &t

			return nil
		}

		trial = &t

		return nil
	})

	return trial, dlqMsg, ok
}

// commitESMReceive applies a trial receive (built by deliverToESM once a
// mapping is known to have actually consumed the message) onto the real
// stored message, then resolves the outcome: delete on success, DLQ-redrive
// once exceedsMaxReceive, leave in place with no DLQ configured, or signal
// the caller to retry. It reports whether deliverToESM's loop should stop.
func (m *Mock) commitESMReceive(ctx context.Context, qd *queueData, id string, trial *sqsMessage, deliverErr error) (done bool) {
	var (
		gone, deleted bool
		dlqMsg        *sqsMessage
	)

	// The queue's current settings decide the outcome: a concurrent
	// SetQueueAttributesRaw may have changed the redrive policy.
	cur, ok := m.queues.Get(qd.info.URL)
	if !ok {
		return true
	}

	_ = cur.rt.Mutate(func(r *queueRuntime) error {
		i := r.messageIndex(id)
		if i < 0 {
			gone = true

			return nil
		}

		r.ownMessages()
		msg := r.updateMessage(i, func(msg *sqsMessage) {
			msg.ReceiveCount = trial.ReceiveCount
			msg.ReceiptHandle = trial.ReceiptHandle
			msg.VisibleAt = trial.VisibleAt
			msg.FirstReceivedAt = trial.FirstReceivedAt
		})

		// deliverToESM's upfront check already redirects a receive that
		// would cross the threshold before ever invoking Lambda for it; the
		// DLQ case here only fires if a concurrent SetQueueAttributesRaw
		// shrank MaxReceiveCount between that check and this commit.
		switch {
		case deliverErr == nil:
			r.removeMessage(i)

			deleted = true
		case exceedsMaxReceive(cur, msg):
			r.removeMessage(i)

			dlqMsg = msg
		}

		return nil
	})

	switch {
	case gone:
		return true
	case deleted:
		m.emitMetric(ctx, "NumberOfMessagesDeleted", 1, "Count", map[string]string{"QueueName": cur.info.Name})

		return true
	case dlqMsg != nil:
		m.moveToDLQ(cur.dlqConfig.TargetQueueURL, cur.info.URL, dlqMsg)

		return true
	}

	// No DLQ configured: one delivery attempt only. The message stays in the
	// queue, invisible until the visibility timeout just set expires, exactly
	// as an unconfigured real SQS/Lambda ESM leaves a failed batch for the
	// next poll. A DLQ that hasn't hit its threshold yet retries immediately.
	return cur.dlqConfig == nil
}

// effectiveDedupID returns the deduplication ID to use, deriving it from the
// body when a FIFO queue has ContentBasedDeduplication enabled and the caller
// supplied none.
func effectiveDedupID(qd *queueData, input *driver.SendMessageInput) string {
	if qd.info.FIFO && input.DeduplicationID == "" && qd.contentBasedDedup {
		return contentDeduplicationID(input.Body)
	}

	return input.DeduplicationID
}

// buildStoredMessage constructs the internal message record for a send.
func (m *Mock) buildStoredMessage(qd *queueData, r *queueRuntime, input *driver.SendMessageInput, now time.Time) *sqsMessage {
	attrs := make(map[string]string, len(input.Attributes))
	for k, v := range input.Attributes {
		attrs[k] = v
	}

	// An explicit per-message 0 overrides the queue delay. Only an omitted
	// value falls back to it.
	delaySeconds := input.DelaySeconds
	if delaySeconds == 0 && !input.DelaySecondsSet {
		delaySeconds = qd.delaySeconds
	}

	var seqNum string
	if qd.info.FIFO {
		seqNum = nextSequenceNumber(r)
	}

	return &sqsMessage{
		ID:                idgen.GenerateID("msg-"),
		Body:              input.Body,
		GroupID:           input.GroupID,
		DeduplicationID:   input.DeduplicationID,
		Attributes:        attrs,
		MessageAttributes: copyMessageAttributes(input.MessageAttributes),
		SystemAttributes:  systemAttributeStrings(input.SystemAttributes),
		SenderID:          senderID(input.SenderID, m.opts.AccountID),
		SequenceNumber:    seqNum,
		VisibleAt:         now.Add(time.Duration(delaySeconds) * time.Second),
		SentAt:            now,
	}
}

// senderID is the SenderId recorded on a sent message: the caller's IAM unique
// id when the wire handler resolved one, else the account id (library callers
// and service-to-service deliveries carry no caller principal).
func senderID(caller, accountID string) string {
	if caller != "" {
		return caller
	}

	return accountID
}

// systemAttributeStrings flattens caller-supplied SQS message system attributes
// (e.g. AWSTraceHeader) into a name->string map for storage. Only the string
// value is retained; system attributes are always String-typed in SQS.
func systemAttributeStrings(in map[string]driver.MessageAttributeValue) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v.StringValue
	}

	return out
}

// contentDeduplicationID derives a FIFO deduplication ID from the message body
// (SHA-256 hex), matching SQS ContentBasedDeduplication.
func contentDeduplicationID(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// copyMessageAttributes returns a defensive copy of typed message attributes.
func copyMessageAttributes(in map[string]driver.MessageAttributeValue) map[string]driver.MessageAttributeValue {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]driver.MessageAttributeValue, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

const sequenceNumberBase = 10000000000000000000 // 20-digit floor, matching SQS width

// nextSequenceNumber returns a monotonically increasing FIFO sequence number.
func nextSequenceNumber(r *queueRuntime) string {
	r.seqCounter++

	return strconv.FormatUint(sequenceNumberBase+r.seqCounter, 10)
}

func validateFIFORequirements(qd *queueData, input *driver.SendMessageInput) error {
	if !qd.info.FIFO {
		return nil
	}

	if input.GroupID == "" {
		return driver.ErrMissingMessageGroupID
	}

	// effectiveDedupID has already filled in the content hash when the queue
	// uses content-based deduplication, so an empty ID here is a real error.
	if input.DeduplicationID == "" {
		return errors.New(errors.InvalidArgument,
			"The queue should either have ContentBasedDeduplication enabled or MessageDeduplicationId provided explicitly")
	}

	return nil
}

func findDuplicate(fifo bool, r *queueRuntime, input *driver.SendMessageInput, now time.Time) (string, bool) {
	if !fifo || input.DeduplicationID == "" {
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

// ReceiveMessages receives messages from the specified SQS queue.
// Returns messages where VisibleAt <= now, and sets a new VisibleAt based on the visibility timeout.
// When WaitTimeSeconds (or the queue's ReceiveMessageWaitTimeSeconds default) is > 0, it long-polls:
// it retries on a short interval until a message is available, the deadline elapses, or ctx is canceled.
func (m *Mock) ReceiveMessages(ctx context.Context, input driver.ReceiveMessageInput) ([]driver.Message, error) {
	qd, ok := m.accessQueue(input.QueueURL)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "queue %q not found", input.QueueURL)
	}

	if err := validateReceive(input.MaxMessages, input.MaxMessagesSet, input.WaitTimeSeconds, input.VisibilityTimeout); err != nil {
		return nil, err
	}

	wait := resolveWaitDuration(qd, input.WaitTimeSeconds, input.WaitTimeSecondsSet)

	results, err := m.pollForMessages(ctx, qd, input, wait)
	if err != nil {
		return nil, err
	}

	m.emitReceiveMetrics(ctx, qd, len(results))

	return results, nil
}

// pollForMessages performs the bounded long-poll loop on the provider clock.
// It never holds qd.mu across the wait: each attempt takes the lock in
// receiveOnce, so messages are marked in flight only after the wait. With a
// FakeClock the deadline is already due, so a long poll answers at once like
// a short poll.
func (m *Mock) pollForMessages(
	ctx context.Context, qd *queueData, input driver.ReceiveMessageInput, wait time.Duration,
) ([]driver.Message, error) {
	results := m.receiveOnce(qd, input)
	if len(results) > 0 || wait <= 0 {
		return results, nil
	}

	deadline := m.opts.Clock.After(wait)

	for {
		more, err := m.awaitPoll(ctx, deadline)
		if err != nil {
			return nil, err
		}

		results = m.receiveOnce(qd, input)
		if len(results) > 0 || !more {
			return results, nil
		}
	}
}

// awaitPoll waits for the next poll tick with the caller's write scope
// parked, so a long poll never holds up a snapshot. It reports false once the
// deadline has passed (one last poll follows), and an error when ctx ends.
func (m *Mock) awaitPoll(ctx context.Context, deadline <-chan time.Time) (bool, error) {
	resume := snapshot.Park(ctx)
	defer resume()

	select {
	case <-deadline:
		return false, nil
	default:
	}

	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-deadline:
		return false, nil
	case <-m.opts.Clock.After(longPollInterval):
		return true, nil
	}
}

// receiveOnce performs a single, immediate receive attempt under the queue lock.
func (m *Mock) receiveOnce(qd *queueData, input driver.ReceiveMessageInput) []driver.Message {
	maxMessages := defaultMaxMessages(input.MaxMessages)

	// An explicit VisibilityTimeout of 0 makes the messages visible again at
	// once. Only an omitted value falls back to the queue default.
	visibilityTimeout := input.VisibilityTimeout
	if visibilityTimeout == 0 && !input.VisibilityTimeoutSet {
		visibilityTimeout = qd.visibilityTimeout
	}

	results := m.receive(qd, maxMessages, visibilityTimeout)
	if results == nil {
		return []driver.Message{}
	}

	return results
}

// receive receives up to maxMessages visible messages and moves the ones
// past the queue's MaxReceiveCount to its dead-letter queue.
func (m *Mock) receive(qd *queueData, maxMessages, visibilityTimeout int) []driver.Message {
	var (
		results []driver.Message
		toDLQ   []*sqsMessage
	)

	now := m.opts.Clock.Now()

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		results, toDLQ = collectVisibleMessages(qd, r, maxMessages, visibilityTimeout, now)

		return nil
	})

	// Published after the source queue's lock is released: the DLQ has its
	// own.
	for _, msg := range toDLQ {
		m.moveToDLQ(qd.dlqConfig.TargetQueueURL, qd.info.URL, msg)
	}

	return results
}

// emitReceiveMetrics records the CloudWatch receive counters for a single receive call.
func (m *Mock) emitReceiveMetrics(ctx context.Context, qd *queueData, count int) {
	dims := map[string]string{"QueueName": qd.info.Name}
	if count > 0 {
		m.emitMetric(ctx, "NumberOfMessagesReceived", float64(count), "Count", dims)
	} else {
		m.emitMetric(ctx, "NumberOfEmptyReceives", 1, "Count", dims)
	}
}

// resolveWaitDuration derives the long-poll window. The request's
// WaitTimeSeconds wins when it was supplied, even as 0, which forces a short
// poll. Otherwise the queue's ReceiveMessageWaitTimeSeconds applies. The
// request value was range-checked by validateReceive.
func resolveWaitDuration(qd *queueData, requested int, requestedSet bool) time.Duration {
	queueDefault := qd.receiveWaitTime

	seconds := requested
	if seconds == 0 && !requestedSet {
		seconds = queueDefault
	}

	return time.Duration(seconds) * time.Second
}

// defaultMaxMessages returns 1 for an omitted MaxNumberOfMessages. Any other
// value was already range-checked by validateReceive.
func defaultMaxMessages(maxMessages int) int {
	if maxMessages == 0 {
		return 1
	}

	return maxMessages
}

// collectVisibleMessages marks up to maxMessages visible messages of r as
// received and returns them, removing the ones past the queue's
// MaxReceiveCount and returning those as toDLQ for the caller to move.
func collectVisibleMessages(
	qd *queueData, r *queueRuntime, maxMessages, visibilityTimeout int, now time.Time,
) (messages []driver.Message, toDLQ []*sqsMessage) {
	var results []driver.Message

	// FIFO: any group that already has an in-flight message (received in a prior
	// call, visibility not yet expired) is skipped entirely this call, so a
	// group's messages are delivered strictly in order across consumers. Within
	// a single call a non-blocked group still yields its consecutive messages
	// (up to MaxNumberOfMessages), matching real SQS FIFO batch receives.
	blocked := fifoInFlightGroups(qd.info.FIFO, r.messages, now)

	r.ownMessages()

	kept := r.messages[:0]

	for i, msg := range r.messages {
		if len(results) >= maxMessages || blocked[msg.GroupID] || msg.VisibleAt.After(now) {
			kept = append(kept, msg)

			continue
		}

		var received driver.Message

		msg = r.updateMessage(i, func(c *sqsMessage) {
			c.ReceiveCount++

			if !exceedsMaxReceive(qd, c) {
				received = buildReceivedMessage(c, visibilityTimeout, now)
			}
		})

		// Check if message exceeded max receive count - move to DLQ.
		if exceedsMaxReceive(qd, msg) {
			toDLQ = append(toDLQ, msg)

			continue
		}

		kept = append(kept, msg)
		results = append(results, received)
	}

	r.messages = kept

	return results, toDLQ
}

// fifoInFlightGroups returns the set of FIFO message groups that have at least
// one in-flight message (VisibleAt in the future) as of now, computed before the
// receive marks anything. Such groups are skipped for this call so their next
// message is not delivered until the in-flight one is deleted or its visibility
// expires. Returns an empty (never nil) set for non-FIFO queues.
func fifoInFlightGroups(fifo bool, messages []*sqsMessage, now time.Time) map[string]bool {
	blocked := make(map[string]bool)
	if !fifo {
		return blocked
	}

	for _, msg := range messages {
		if msg.GroupID != "" && msg.VisibleAt.After(now) {
			blocked[msg.GroupID] = true
		}
	}

	return blocked
}

func buildReceivedMessage(msg *sqsMessage, visibilityTimeout int, now time.Time) driver.Message {
	// Generate a new receipt handle for this receive.
	receiptHandle := idgen.GenerateID(receiptHandlePrefix)
	msg.ReceiptHandle = receiptHandle
	msg.VisibleAt = now.Add(time.Duration(visibilityTimeout) * time.Second)

	if msg.FirstReceivedAt.IsZero() {
		msg.FirstReceivedAt = now
	}

	attrs := make(map[string]string, len(msg.Attributes))
	for k, v := range msg.Attributes {
		attrs[k] = v
	}

	sysAttrs := map[string]string{
		"SentTimestamp":                    strconv.FormatInt(msg.SentAt.UnixMilli(), 10),
		"ApproximateReceiveCount":          strconv.Itoa(msg.ReceiveCount),
		"ApproximateFirstReceiveTimestamp": strconv.FormatInt(msg.FirstReceivedAt.UnixMilli(), 10),
		"SenderId":                         msg.SenderID,
	}
	if msg.SequenceNumber != "" {
		sysAttrs["SequenceNumber"] = msg.SequenceNumber
	}

	if msg.GroupID != "" {
		sysAttrs["MessageGroupId"] = msg.GroupID
	}

	if msg.DeduplicationID != "" {
		sysAttrs["MessageDeduplicationId"] = msg.DeduplicationID
	}

	// Caller-supplied system attributes (e.g. AWSTraceHeader) round-trip verbatim.
	for k, v := range msg.SystemAttributes {
		sysAttrs[k] = v
	}

	return driver.Message{
		MessageID:         msg.ID,
		ReceiptHandle:     receiptHandle,
		Body:              msg.Body,
		Attributes:        attrs,
		MessageAttributes: copyMessageAttributes(msg.MessageAttributes),
		SystemAttributes:  sysAttrs,
		SequenceNumber:    msg.SequenceNumber,
		GroupID:           msg.GroupID,
	}
}

// exceedsMaxReceive reports whether msg's receive count has now exceeded the
// queue's configured DLQ MaxReceiveCount. Shared by ReceiveMessages (see
// collectVisibleMessages) and Lambda event-source-mapping delivery (see
// deliverToESM) so both polling paths honor the same redrive threshold.
func exceedsMaxReceive(qd *queueData, msg *sqsMessage) bool {
	return qd.dlqConfig != nil && qd.dlqConfig.MaxReceiveCount > 0 && msg.ReceiveCount > qd.dlqConfig.MaxReceiveCount
}

// moveToDLQ moves a message to the dead-letter queue, recording the source
// queue URL so a later DLQ redrive can return it to its origin.
func (m *Mock) moveToDLQ(dlqURL, sourceURL string, msg *sqsMessage) {
	dlq, ok := m.queues.Get(dlqURL)
	if !ok {
		return
	}

	dlqMsg := &sqsMessage{
		ID:                msg.ID,
		Body:              msg.Body,
		GroupID:           msg.GroupID,
		Attributes:        msg.Attributes,
		MessageAttributes: msg.MessageAttributes,
		SenderID:          msg.SenderID,
		VisibleAt:         m.opts.Clock.Now(),
		SentAt:            m.opts.Clock.Now(),
		sourceQueueURL:    sourceURL,
	}

	_ = dlq.rt.Mutate(func(r *queueRuntime) error {
		r.appendMessage(dlqMsg)

		return nil
	})

	m.markActive(dlqURL)
}

// DeleteMessage deletes a message from the specified queue using its receipt handle.
func (m *Mock) DeleteMessage(ctx context.Context, queueURL, receiptHandle string) error {
	qd, ok := m.accessQueue(queueURL)
	if !ok {
		return errors.Newf(errors.NotFound, "queue %q not found", queueURL)
	}

	if !isWellFormedReceiptHandle(receiptHandle) {
		// AWS rejects a syntactically-invalid receipt handle with
		// ReceiptHandleIsInvalid (FailedPrecondition maps to that wire code),
		// distinct from the idempotent no-op for a stale but well-formed handle.
		return errors.Newf(errors.FailedPrecondition, "receipt handle %q is invalid", receiptHandle)
	}

	deleted := false

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		i := slices.IndexFunc(r.messages, func(msg *sqsMessage) bool { return msg.ReceiptHandle == receiptHandle })
		if i >= 0 {
			r.ownMessages()
			r.removeMessage(i)

			deleted = true
		}

		return nil
	})

	// DeleteMessage is idempotent: an old/stale (but well-formed) receipt handle
	// against an existing queue succeeds without deleting anything. The metric
	// is published after the lock is released, since an alarm on it may
	// deliver back into this queue.
	if deleted {
		m.emitMetric(ctx, "NumberOfMessagesDeleted", 1, "Count", map[string]string{"QueueName": qd.info.Name})
	}

	return nil
}

// receiptHandlePrefix starts every receipt handle a receive issues; the rest is
// hex.
const receiptHandlePrefix = "receipt-"

// isWellFormedReceiptHandle reports whether handle is one a receive could have
// issued. SQS decodes a receipt handle and rejects one it did not issue (for
// example "not-a-handle") with ReceiptHandleIsInvalid, while a stale handle of
// a message already deleted still passes, so DeleteMessage stays idempotent
// for it.
func isWellFormedReceiptHandle(handle string) bool {
	hexPart, ok := strings.CutPrefix(handle, receiptHandlePrefix)
	if !ok || hexPart == "" {
		return false
	}

	for _, r := range hexPart {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}

	return true
}

// ChangeVisibility changes the visibility timeout of a message in the specified queue.
func (m *Mock) ChangeVisibility(_ context.Context, queueURL, receiptHandle string, timeout int) error {
	qd, ok := m.accessQueue(queueURL)
	if !ok {
		return errors.Newf(errors.NotFound, "queue %q not found", queueURL)
	}

	now := m.opts.Clock.Now()

	return qd.rt.Mutate(func(r *queueRuntime) error {
		i := slices.IndexFunc(r.messages, func(msg *sqsMessage) bool { return msg.ReceiptHandle == receiptHandle })
		if i < 0 {
			// The queue exists but no in-flight message carries this handle. AWS
			// reports this as ReceiptHandleIsInvalid, not a missing-queue error;
			// FailedPrecondition is mapped to that wire code by the SQS handler.
			return errors.Newf(errors.FailedPrecondition, "receipt handle %q is invalid", receiptHandle)
		}

		r.ownMessages()
		r.updateMessage(i, func(msg *sqsMessage) {
			msg.VisibleAt = now.Add(time.Duration(timeout) * time.Second)
		})

		return nil
	})
}

// ChangeVisibilityBatch changes the visibility timeout of up to 10 messages.
func (m *Mock) ChangeVisibilityBatch(
	ctx context.Context, queue string, entries []driver.BatchVisibilityEntry,
) (*driver.BatchDeleteResult, error) {
	if err := validateBatch(entries, func(e *driver.BatchVisibilityEntry) string { return e.ID }); err != nil {
		return nil, err
	}

	result := &driver.BatchDeleteResult{}

	for _, entry := range entries {
		if err := m.ChangeVisibility(ctx, queue, entry.ReceiptHandle, entry.VisibilityTimeout); err != nil {
			result.Failed = append(result.Failed, driver.BatchSendFailEntry{
				ID: entry.ID, Code: batchCodeBadHandle, Message: errors.Message(err),
			})

			continue
		}

		result.Successful = append(result.Successful, entry.ID)
	}

	return result, nil
}

// SendMessageBatch sends up to 10 messages to the specified SQS queue.
func (m *Mock) SendMessageBatch(
	ctx context.Context, queue string, entries []driver.BatchSendEntry,
) (*driver.BatchSendResult, error) {
	if err := validateBatch(entries, func(e *driver.BatchSendEntry) string { return e.ID }); err != nil {
		return nil, err
	}

	totalBytes := 0
	for i := range entries {
		totalBytes += messageSizeBytes(entries[i].Body, entries[i].MessageAttributes)
	}

	if totalBytes > maxBatchRequestBytes {
		return nil, errors.NewReasonf(errors.InvalidArgument, "BatchRequestTooLong",
			"Batch requests cannot be longer than %d bytes. You have sent %d bytes.", maxBatchRequestBytes, totalBytes)
	}

	for i := range entries {
		if err := validateSystemAttributes(entries[i].SystemAttributes); err != nil {
			return nil, err
		}
	}

	result := &driver.BatchSendResult{}

	for _, entry := range entries {
		input := batchEntryToSendInput(queue, &entry)

		out, err := m.SendMessage(ctx, input)
		if err != nil {
			result.Failed = append(result.Failed, driver.BatchSendFailEntry{
				ID: entry.ID, Code: batchFailureCode(err), Message: errors.Message(err),
			})

			continue
		}

		result.Successful = append(result.Successful, driver.BatchSendResultEntry{
			ID: entry.ID, MessageID: out.MessageID, SequenceNumber: out.SequenceNumber,
		})
	}

	return result, nil
}

// messageSizeBytes returns the SQS message size counted toward the per-message
// and batch limits: the body plus every user message attribute component.
// SystemAttributes are excluded because AWS does not count them toward message
// size.
func messageSizeBytes(body string, attrs map[string]driver.MessageAttributeValue) int {
	size := len(body)
	for name, attr := range attrs {
		size += len(name) + len(attr.DataType) + len(attr.StringValue) + len(attr.BinaryValue)
	}

	return size
}

func batchEntryToSendInput(queue string, entry *driver.BatchSendEntry) driver.SendMessageInput {
	return driver.SendMessageInput{
		QueueURL:          queue,
		Body:              entry.Body,
		DelaySeconds:      entry.DelaySeconds,
		DelaySecondsSet:   entry.DelaySecondsSet,
		GroupID:           entry.GroupID,
		DeduplicationID:   entry.DeduplicationID,
		Attributes:        entry.Attributes,
		MessageAttributes: entry.MessageAttributes,
		SystemAttributes:  entry.SystemAttributes,
		SenderID:          entry.SenderID,
	}
}

// DeleteMessageBatch deletes up to 10 messages from the specified SQS queue.
func (m *Mock) DeleteMessageBatch(
	ctx context.Context, queue string, entries []driver.BatchDeleteEntry,
) (*driver.BatchDeleteResult, error) {
	if err := validateBatch(entries, func(e *driver.BatchDeleteEntry) string { return e.ID }); err != nil {
		return nil, err
	}

	if _, ok := m.accessQueue(queue); !ok {
		return nil, errors.Newf(errors.NotFound, "queue %q not found", queue)
	}

	result := &driver.BatchDeleteResult{}

	for _, entry := range entries {
		err := m.DeleteMessage(ctx, queue, entry.ReceiptHandle)
		if err != nil {
			code := batchFailureCode(err)
			if errors.IsFailedPrecondition(err) {
				code = batchCodeBadHandle
			}

			result.Failed = append(result.Failed, driver.BatchSendFailEntry{
				ID: entry.ID, Code: code, Message: errors.Message(err),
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
	qd, ok := m.accessQueue(queue)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "queue %q not found", queue)
	}

	if err := validateReceive(opts.MaxMessages, false, opts.WaitTimeSeconds, opts.VisibilityTimeout); err != nil {
		return nil, err
	}

	maxMsgs := defaultMaxMessages(opts.MaxMessages)

	visTimeout := opts.VisibilityTimeout
	if visTimeout == 0 {
		visTimeout = qd.visibilityTimeout
	}

	results := m.receive(qd, maxMsgs, visTimeout)
	if results == nil {
		results = []driver.Message{}
	}

	// Published after the lock is released, like ReceiveMessages.
	m.emitReceiveMetrics(ctx, qd, len(results))

	return results, nil
}

// GetQueueAttributes returns detailed attributes of the specified queue.
func (m *Mock) GetQueueAttributes(
	_ context.Context, queue string,
) (*driver.QueueAttributes, error) {
	qd, ok := m.accessQueue(queue)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "queue %q not found", queue)
	}

	// ApproximateNumberOfMessagesNotVisible counts in-flight messages only
	// (received, not yet deleted or expired); delayed messages are reported
	// separately, matching the CloudWatch gauges.
	g := sampleGauges(qd.info.FIFO, qd.rt.Load().messages, m.opts.Clock.Now())
	visible, notVisible, delayed := g.visible, g.notVisible, g.delayed

	return &driver.QueueAttributes{
		DelaySeconds:                  qd.delaySeconds,
		MaximumMessageSize:            qd.maxMessageSize,
		MessageRetentionPeriod:        qd.messageRetention,
		VisibilityTimeout:             qd.visibilityTimeout,
		ApproximateMessageCount:       visible,
		ApproximateNotVisibleCount:    notVisible,
		ApproximateDelayedCount:       delayed,
		CreatedAt:                     qd.createdAt,
		LastModifiedAt:                qd.lastModifiedAt,
		FifoQueue:                     qd.info.FIFO,
		ContentBasedDeduplication:     qd.contentBasedDedup,
		RedrivePolicy:                 qd.redrivePolicy,
		RedriveAllowPolicy:            qd.redriveAllowPolicy,
		ReceiveMessageWaitTimeSeconds: qd.receiveWaitTime,
		Policy:                        qd.policy,
		KmsMasterKeyID:                qd.kmsMasterKeyID,
		KmsDataKeyReusePeriodSeconds:  qd.kmsDataKeyReuse,
		SqsManagedSseEnabled:          qd.sqsManagedSSE,
		DeduplicationScope:            qd.deduplicationScope,
		FifoThroughputLimit:           qd.fifoThroughputLim,
	}, nil
}

// SetQueueAttributes updates the attributes of the specified queue.
func (m *Mock) SetQueueAttributes(
	_ context.Context, queue string, attrs map[string]int,
) error {
	return m.editQueue(queue, func(qd *queueData) error {
		applyQueueAttributes(qd, attrs)
		qd.lastModifiedAt = m.opts.Clock.Now()

		return nil
	})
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

	if v, ok := attrs["ReceiveMessageWaitTimeSeconds"]; ok {
		qd.receiveWaitTime = v
	}
}

// SetQueueAttributesRaw applies the full set of SQS SetQueueAttributes string
// attributes, including non-numeric ones (RedrivePolicy, ContentBasedDeduplication,
// Policy, KmsMasterKeyId) that the numeric SetQueueAttributes path cannot express.
// It is AWS-specific and used directly by the SQS wire handler.
func (m *Mock) SetQueueAttributesRaw(_ context.Context, queue string, attrs map[string]string) error {
	// The dead-letter target is resolved before the write, which holds the
	// queue store that the lookup reads.
	var dlq *driver.DeadLetterConfig
	if v, ok := attrs["RedrivePolicy"]; ok {
		dlq = m.parseRedrivePolicy(v)
	}

	return m.editQueue(queue, func(qd *queueData) error {
		if err := validateQueueAttributes(attrs, queueAttrOpSet, qd.info.FIFO); err != nil {
			return err
		}

		m.applyRawAttributes(qd, attrs, dlq)

		return nil
	})
}

// applyRawAttributes applies SetQueueAttributesRaw's attributes to qd. dlq is
// the dead-letter target the RedrivePolicy attribute resolves to.
func (m *Mock) applyRawAttributes(qd *queueData, attrs map[string]string, dlq *driver.DeadLetterConfig) {
	applyQueueAttributes(qd, parseNumericAttrs(attrs))

	if v, ok := attrs["RedrivePolicy"]; ok {
		qd.redrivePolicy = v
		qd.dlqConfig = dlq
	}

	if v, ok := attrs["RedriveAllowPolicy"]; ok {
		qd.redriveAllowPolicy = v
	}

	if v, ok := attrs["ContentBasedDeduplication"]; ok {
		qd.contentBasedDedup = v == attrTrue
	}

	if v, ok := attrs["Policy"]; ok {
		qd.policy = v
	}

	applyEncryptionAttrs(qd, attrs)
	applyFifoThroughputAttrs(qd, attrs)

	qd.lastModifiedAt = m.opts.Clock.Now()
}

// applyEncryptionAttrs applies the SSE-KMS / SSE-SQS attributes, enforcing the
// SQS rule that the two encryption options are mutually exclusive: setting a
// KMS key disables SSE-SQS, and enabling SSE-SQS clears any KMS key.
func applyEncryptionAttrs(qd *queueData, attrs map[string]string) {
	if v, ok := attrs["KmsMasterKeyId"]; ok {
		qd.kmsMasterKeyID = v
		if v != "" {
			qd.sqsManagedSSE = false
		}
	}

	if v, ok := attrs["KmsDataKeyReusePeriodSeconds"]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			qd.kmsDataKeyReuse = n
		}
	}

	if v, ok := attrs["SqsManagedSseEnabled"]; ok {
		qd.sqsManagedSSE = v == attrTrue
		if qd.sqsManagedSSE {
			qd.kmsMasterKeyID = ""
		}
	}
}

// applyFifoThroughputAttrs applies the FIFO high-throughput attributes.
func applyFifoThroughputAttrs(qd *queueData, attrs map[string]string) {
	if v, ok := attrs["DeduplicationScope"]; ok {
		qd.deduplicationScope = v
	}

	if v, ok := attrs["FifoThroughputLimit"]; ok {
		qd.fifoThroughputLim = v
	}
}

// parseNumericAttrs extracts the integer-valued queue attributes from a raw
// string attribute map, skipping absent or non-numeric entries.
func parseNumericAttrs(attrs map[string]string) map[string]int {
	keys := []string{
		"DelaySeconds", "VisibilityTimeout", "MaximumMessageSize",
		"MessageRetentionPeriod", "ReceiveMessageWaitTimeSeconds",
	}

	numeric := make(map[string]int, len(keys))

	for _, k := range keys {
		if v, ok := attrs[k]; ok {
			if n, err := strconv.Atoi(v); err == nil {
				numeric[k] = n
			}
		}
	}

	return numeric
}

// ListDeadLetterSourceQueues returns the URLs of queues whose RedrivePolicy
// targets the given DLQ URL.
func (m *Mock) ListDeadLetterSourceQueues(_ context.Context, dlqURL string) ([]string, error) {
	dlq, ok := m.accessQueue(dlqURL)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "queue %q not found", dlqURL)
	}

	var sources []string

	for _, qd := range m.queues.SortedValues() {
		if qd.dlqConfig != nil && qd.dlqConfig.TargetQueueURL == dlq.info.URL {
			sources = append(sources, qd.info.URL)
		}
	}

	return sources, nil
}

// PurgeQueue removes all messages from the specified queue.
func (m *Mock) PurgeQueue(_ context.Context, queue string) error {
	qd, ok := m.accessQueue(queue)
	if !ok {
		return errors.Newf(errors.NotFound, "queue %q not found", queue)
	}

	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		r.messages = nil

		return nil
	})

	return m.editQueue(queue, func(qd *queueData) error {
		qd.lastModifiedAt = m.opts.Clock.Now()

		return nil
	})
}
