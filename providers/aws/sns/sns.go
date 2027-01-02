// Package sns provides an in-memory mock implementation of AWS Simple Notification Service.
package sns

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	qdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The driver interfaces Mock implements.
var (
	_ driver.Notification = (*Mock)(nil)
	_ driver.SNSTagger    = (*Mock)(nil)
	_ driver.SNSTopics    = (*Mock)(nil)
)

// Subscription lifecycle states.
const (
	statusConfirmed = "confirmed"
	statusPending   = "pending"
)

// SNS message-structure and message-attribute constants.
const (
	messageStructureJSON  = "json"
	defaultProtocolKey    = "default"
	protocolSQS           = "sqs"
	snsServicePrincipal   = "sns.amazonaws.com"
	protocolLambda        = "lambda"
	messageAttrTypeString = "String"
)

// fifoSuffix is the mandatory topic-name suffix for a FIFO SNS topic.
const fifoSuffix = ".fifo"

// maxTopicNameLen is the longest topic name SNS accepts, including a .fifo suffix.
const maxTopicNameLen = 256

// topicNamePattern matches the characters SNS allows in a topic name, before any .fifo suffix.
var topicNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// SNS delivery-outcome metric names.
const (
	metricNotificationsDelivered = "NumberOfNotificationsDelivered"
	metricNotificationsFailed    = "NumberOfNotificationsFailed"
)

type publishedMessage struct {
	ID         string
	TopicID    string
	Subject    string
	Message    string
	Attributes map[string]string
}

type topicData struct {
	info          driver.TopicInfo
	subscriptions *memstore.Store[driver.SubscriptionInfo] //clonegen:share
	// messages is append-only: a writer appends past the length every
	// published copy sees, so clones share the array.
	messages []publishedMessage //clonegen:share
	deleted  int                // monotonic count of unsubscribed endpoints
}

// confirmationProtocols is the set of SNS protocols whose subscriptions start
// out pending until ConfirmSubscription is called. sqs/lambda/sms/application/
// firehose auto-confirm.
var confirmationProtocols = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"http":       {},
	"https":      {},
	"email":      {},
	"email-json": {},
}

func requiresConfirmation(protocol string) bool {
	_, ok := confirmationProtocols[protocol]
	return ok
}

// validProtocols is the set of delivery protocols SNS Subscribe accepts. Any
// other value is rejected with InvalidParameter, matching real SNS.
var validProtocols = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"http":        {},
	"https":       {},
	"email":       {},
	"email-json":  {},
	"sms":         {},
	"sqs":         {},
	"application": {},
	"lambda":      {},
	"firehose":    {},
}

func isValidProtocol(protocol string) bool {
	_, ok := validProtocols[protocol]
	return ok
}

// SQSDeliverer delivers an SNS notification into an SQS queue identified by
// its ARN. The SQS mock satisfies this, enabling real SNS -> SQS fan-out.
// DeliverExternalFIFO carries the FIFO MessageGroupId / MessageDeduplicationId so
// a FIFO topic fanning out to a FIFO SQS queue (which requires a group id) is not
// silently rejected; group/dedup are empty for standard delivery.
type SQSDeliverer interface {
	DeliverExternal(ctx context.Context, queueARN, body string) error
	DeliverExternalFIFO(ctx context.Context, queueARN, body, groupID, dedupID string) error
	// DeliverFromService is DeliverExternalFIFO on behalf of an AWS service
	// principal; the queue's resource policy is enforced under EnforceAuth.
	// attrs carries the publish's message attributes for a raw-delivery subscription.
	DeliverFromService(
		ctx context.Context, queueARN, body, groupID, dedupID, service, sourceARN string,
		attrs map[string]qdriver.MessageAttributeValue,
	) error
}

// LambdaInvoker asynchronously invokes a Lambda function by ARN with an SNS event
// payload. The Lambda mock satisfies this, enabling real SNS -> Lambda fan-out.
type LambdaInvoker interface {
	InvokeExternal(ctx context.Context, functionARN string, payload []byte) error
}

// Mock is an in-memory mock implementation of the AWS SNS service.
type Mock struct {
	topics     *memstore.Store[*topicData]
	opts       *config.Options
	monitoring mondriver.Monitoring
	sqs        SQSDeliverer
	lambda     LambdaInvoker
	httpState

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetSQSDeliverer wires the SQS backend so publishes fan out to SQS subscriptions.
func (m *Mock) SetSQSDeliverer(d SQSDeliverer) {
	m.sqs = d
}

// SetLambdaInvoker wires the Lambda backend so publishes fan out to
// lambda-protocol subscriptions.
func (m *Mock) SetLambdaInvoker(l LambdaInvoker) {
	m.lambda = l
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, unit string, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: "AWS/SNS", MetricName: metricName, Value: value, Unit: unit,
		Dimensions: dims, Timestamp: m.opts.Clock.Now(),
	}})
}

// New creates a new SNS mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		topics:    memstore.New[*topicData](counted),
		opts:      opts,
		httpState: newHTTPState(opts),
	}
}

// CreateTopic creates a new SNS topic.
// arnRegion returns the region field of an SNS ARN
// (arn:aws:sns:<region>:<account>:<name>), or fallback when the ARN is
// malformed. A topic's stored ARN is the source of truth for its region, so a
// subscription ARN and the notification-envelope URLs are derived from it rather
// than the configured default.
func arnRegion(arn, fallback string) string {
	const regionField, minFields = 3, 6

	parts := strings.Split(arn, ":")
	if len(parts) < minFields || parts[regionField] == "" {
		return fallback
	}

	return parts[regionField]
}

// validTopicName reports whether name is 1-256 characters of letters, digits, hyphens and
// underscores, with the .fifo suffix allowed only for FIFO topics.
func validTopicName(name string, fifo bool) bool {
	if len(name) > maxTopicNameLen {
		return false
	}

	if fifo {
		name = strings.TrimSuffix(name, fifoSuffix)
	}

	return topicNamePattern.MatchString(name)
}

//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateTopic(_ context.Context, cfg driver.TopicConfig) (*driver.TopicInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	if cfg.FifoTopic && !strings.HasSuffix(cfg.Name, fifoSuffix) {
		return nil, errors.New(errors.InvalidArgument,
			"Invalid parameter: Name Reason: FIFO Topic Names must end with .fifo")
	}

	if !validTopicName(cfg.Name, cfg.FifoTopic) {
		return nil, errors.New(errors.InvalidArgument, "Invalid parameter: Topic Name")
	}

	if m.topics.Has(cfg.Name) {
		return nil, errors.Newf(errors.AlreadyExists, "topic %q already exists", cfg.Name)
	}

	arn := idgen.AWSARN("sns", m.opts.Region, m.opts.AccountID, cfg.Name)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	info := driver.TopicInfo{
		ID:                        idgen.GenerateID("topic-"),
		Name:                      cfg.Name,
		Scope:                     cfg.Scope,
		ResourceID:                arn,
		DisplayName:               cfg.DisplayName,
		Policy:                    cfg.Policy,
		DeliveryPolicy:            cfg.DeliveryPolicy,
		KmsMasterKeyID:            cfg.KmsMasterKeyID,
		FifoTopic:                 cfg.FifoTopic,
		ContentBasedDeduplication: cfg.ContentBasedDeduplication,
		SubscriptionCount:         0,
		Tags:                      tags,
	}

	applyCreateFeedbackAttrs(&info, &cfg)

	td := &topicData{
		info:          info,
		subscriptions: memstore.New[driver.SubscriptionInfo](memstore.WithCounter(m.writes)),
	}

	m.topics.Set(cfg.Name, td)

	result := info

	return &result, nil
}

// DeleteTopic deletes an SNS topic by name.
func (m *Mock) DeleteTopic(_ context.Context, id string) error {
	if !m.topics.Delete(id) {
		return errors.Newf(errors.NotFound, "topic %q not found", id)
	}

	return nil
}

// GetTopic retrieves information about an SNS topic.
func (m *Mock) GetTopic(_ context.Context, id string) (*driver.TopicInfo, error) {
	td, ok := m.topics.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", id)
	}

	result := td.withCounts()

	return &result, nil
}

// withCounts returns a copy of the topic info with the confirmed/pending/deleted
// subscription counters populated from live subscription state.
func (td *topicData) withCounts() driver.TopicInfo {
	info := td.info

	var confirmed, pending int

	for _, s := range td.subscriptions.All() {
		if s.Status == statusPending {
			pending++
		} else {
			confirmed++
		}
	}

	info.SubscriptionsConfirmed = confirmed
	info.SubscriptionsPending = pending
	info.SubscriptionsDeleted = td.deleted
	info.SubscriptionCount = confirmed + pending

	return info
}

// ListTopics lists all SNS topics visible under the given scope filter.
func (m *Mock) ListTopics(_ context.Context, filter scope.Scope) ([]driver.TopicInfo, error) {
	all := m.topics.SortedValues()

	topics := make([]driver.TopicInfo, 0, len(all))

	for _, td := range all {
		if !td.info.Scope.Matches(filter) {
			continue
		}

		topics = append(topics, td.withCounts())
	}

	return topics, nil
}

// UpdateTopic replaces the mutable fields of an existing topic, ARM
// CreateOrUpdate-on-existing semantics (display name and tags come from the
// request; identity is preserved).
func (m *Mock) UpdateTopic(_ context.Context, cfg driver.TopicConfig) (*driver.TopicInfo, error) {
	var updated *topicData

	found, err := m.topics.Mutate(cfg.Name, func(p **topicData) error {
		td := *p
		if err := applyTopicUpdate(&td.info, &cfg); err != nil {
			return err
		}

		updated = td

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", cfg.Name)
	}

	if err != nil {
		return nil, err
	}

	result := updated.withCounts()

	return &result, nil
}

// applyTopicUpdate copies the set fields of cfg onto info.
func applyTopicUpdate(info *driver.TopicInfo, cfg *driver.TopicConfig) error {
	if cfg.ContentBasedDeduplicationSet && !info.FifoTopic {
		return errors.New(errors.InvalidArgument,
			"Invalid parameter: Attributes Reason: ContentBasedDeduplication attribute "+
				"is not applicable for standard topics")
	}

	setIfNonEmpty(&info.DisplayName, cfg.DisplayName)

	if cfg.Tags != nil {
		info.Tags = maps.Clone(cfg.Tags)
	}

	setIfNonEmpty(&info.Policy, cfg.Policy)
	setIfNonEmpty(&info.DeliveryPolicy, cfg.DeliveryPolicy)
	setIfNonEmpty(&info.KmsMasterKeyID, cfg.KmsMasterKeyID)

	if cfg.ContentBasedDeduplicationSet {
		info.ContentBasedDeduplication = cfg.ContentBasedDeduplication
	}

	applyUpdateFeedbackAttrs(info, cfg)

	if !cfg.Scope.IsZero() {
		info.Scope = cfg.Scope
	}

	return nil
}

// applyCreateFeedbackAttrs copies SignatureVersion, TracingConfig,
// ArchivePolicy, and the per-protocol delivery-status feedback attributes from
// a CreateTopic config onto the new topic's info, unconditionally (a create
// always applies the field exactly as given, including its zero value).
func applyCreateFeedbackAttrs(info *driver.TopicInfo, cfg *driver.TopicConfig) {
	info.SignatureVersion = cfg.SignatureVersion
	info.TracingConfig = cfg.TracingConfig
	info.ArchivePolicy = cfg.ArchivePolicy
	info.ApplicationSuccessFeedbackRoleArn = cfg.ApplicationSuccessFeedbackRoleArn
	info.ApplicationFailureFeedbackRoleArn = cfg.ApplicationFailureFeedbackRoleArn
	info.ApplicationSuccessFeedbackSampleRate = cfg.ApplicationSuccessFeedbackSampleRate
	info.HTTPSuccessFeedbackRoleArn = cfg.HTTPSuccessFeedbackRoleArn
	info.HTTPFailureFeedbackRoleArn = cfg.HTTPFailureFeedbackRoleArn
	info.HTTPSuccessFeedbackSampleRate = cfg.HTTPSuccessFeedbackSampleRate
	info.LambdaSuccessFeedbackRoleArn = cfg.LambdaSuccessFeedbackRoleArn
	info.LambdaFailureFeedbackRoleArn = cfg.LambdaFailureFeedbackRoleArn
	info.LambdaSuccessFeedbackSampleRate = cfg.LambdaSuccessFeedbackSampleRate
	info.SQSSuccessFeedbackRoleArn = cfg.SQSSuccessFeedbackRoleArn
	info.SQSFailureFeedbackRoleArn = cfg.SQSFailureFeedbackRoleArn
	info.SQSSuccessFeedbackSampleRate = cfg.SQSSuccessFeedbackSampleRate
	info.FirehoseSuccessFeedbackRoleArn = cfg.FirehoseSuccessFeedbackRoleArn
	info.FirehoseFailureFeedbackRoleArn = cfg.FirehoseFailureFeedbackRoleArn
	info.FirehoseSuccessFeedbackSampleRate = cfg.FirehoseSuccessFeedbackSampleRate
}

// setIfNonEmpty assigns src to *dst only when src is non-empty, mirroring the
// no-clear-via-empty-string convention UpdateTopic already applies to
// DeliveryPolicy/KmsMasterKeyID: SetTopicAttributes sets one attribute per
// call, so an update config only ever carries an opinion on the attribute(s)
// the caller actually named.
func setIfNonEmpty(dst *string, src string) {
	if src != "" {
		*dst = src
	}
}

// applyUpdateFeedbackAttrs merges SignatureVersion, TracingConfig,
// ArchivePolicy, and the per-protocol delivery-status feedback attributes from
// an UpdateTopic (SetTopicAttributes) config onto an existing topic's info,
// leaving any attribute the caller didn't name (empty in cfg) unchanged.
func applyUpdateFeedbackAttrs(info *driver.TopicInfo, cfg *driver.TopicConfig) {
	setIfNonEmpty(&info.SignatureVersion, cfg.SignatureVersion)
	setIfNonEmpty(&info.TracingConfig, cfg.TracingConfig)
	setIfNonEmpty(&info.ArchivePolicy, cfg.ArchivePolicy)
	setIfNonEmpty(&info.ApplicationSuccessFeedbackRoleArn, cfg.ApplicationSuccessFeedbackRoleArn)
	setIfNonEmpty(&info.ApplicationFailureFeedbackRoleArn, cfg.ApplicationFailureFeedbackRoleArn)
	setIfNonEmpty(&info.ApplicationSuccessFeedbackSampleRate, cfg.ApplicationSuccessFeedbackSampleRate)
	setIfNonEmpty(&info.HTTPSuccessFeedbackRoleArn, cfg.HTTPSuccessFeedbackRoleArn)
	setIfNonEmpty(&info.HTTPFailureFeedbackRoleArn, cfg.HTTPFailureFeedbackRoleArn)
	setIfNonEmpty(&info.HTTPSuccessFeedbackSampleRate, cfg.HTTPSuccessFeedbackSampleRate)
	setIfNonEmpty(&info.LambdaSuccessFeedbackRoleArn, cfg.LambdaSuccessFeedbackRoleArn)
	setIfNonEmpty(&info.LambdaFailureFeedbackRoleArn, cfg.LambdaFailureFeedbackRoleArn)
	setIfNonEmpty(&info.LambdaSuccessFeedbackSampleRate, cfg.LambdaSuccessFeedbackSampleRate)
	setIfNonEmpty(&info.SQSSuccessFeedbackRoleArn, cfg.SQSSuccessFeedbackRoleArn)
	setIfNonEmpty(&info.SQSFailureFeedbackRoleArn, cfg.SQSFailureFeedbackRoleArn)
	setIfNonEmpty(&info.SQSSuccessFeedbackSampleRate, cfg.SQSSuccessFeedbackSampleRate)
	setIfNonEmpty(&info.FirehoseSuccessFeedbackRoleArn, cfg.FirehoseSuccessFeedbackRoleArn)
	setIfNonEmpty(&info.FirehoseFailureFeedbackRoleArn, cfg.FirehoseFailureFeedbackRoleArn)
	setIfNonEmpty(&info.FirehoseSuccessFeedbackSampleRate, cfg.FirehoseSuccessFeedbackSampleRate)
}

// Subscribe creates a subscription to an SNS topic.
func (m *Mock) Subscribe(ctx context.Context, cfg driver.SubscriptionConfig) (*driver.SubscriptionInfo, error) {
	td, ok := m.topics.Get(cfg.TopicID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", cfg.TopicID)
	}

	if err := validateSubscribe(&cfg); err != nil {
		return nil, err
	}

	base := baseURL(ctx, arnRegion(td.info.ResourceID, m.opts.Region))

	// Subscribe is idempotent on (TopicArn, Protocol, Endpoint): real SNS
	// returns the existing subscription (pending or confirmed) instead of
	// creating a duplicate. The topic's Mutate serializes the scan-then-create
	// so two concurrent identical Subscribe calls can't both observe "not found"
	// and each create their own subscription.
	var (
		sub     driver.SubscriptionInfo
		created bool
		cur     *topicData
	)

	found, err := m.topics.Mutate(cfg.TopicID, func(p **topicData) error {
		var err error

		cur = *p
		sub, created, err = m.subscribeLocked(cur, &cfg)

		return err
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", cfg.TopicID)
	}

	if err != nil {
		return nil, err
	}

	// A new http(s) subscription, or a re-subscribe of a still-pending one,
	// gets a confirmation.
	if isHTTPProtocol(sub.Protocol) && (created || sub.Status == statusPending) {
		m.controlMessage(ctx, cur, &sub, msgTypeSubscribe, base)
	}

	result := sub

	return &result, nil
}

// subscribeLocked returns td's subscription matching cfg, creating it when
// none exists. Callers run it inside the topic's Mutate.
func (m *Mock) subscribeLocked(td *topicData, cfg *driver.SubscriptionConfig) (driver.SubscriptionInfo, bool, error) {
	for _, s := range td.subscriptions.All() {
		if s.Protocol == cfg.Protocol && s.Endpoint == cfg.Endpoint {
			return s, false, nil
		}
	}

	sub, err := m.newSubscription(td, cfg)
	if err != nil {
		return sub, false, err
	}

	td.subscriptions.Set(sub.ID, sub)

	return sub, true, nil
}

// validateSubscribe checks the Subscribe request's protocol and endpoint.
func validateSubscribe(cfg *driver.SubscriptionConfig) error {
	if cfg.Protocol == "" {
		return errors.New(errors.InvalidArgument, "protocol is required")
	}

	if !isValidProtocol(cfg.Protocol) {
		return errors.Newf(errors.InvalidArgument,
			"Invalid parameter: Protocol Reason: %s protocol is not supported", cfg.Protocol)
	}

	if cfg.Endpoint == "" {
		return errors.New(errors.InvalidArgument, "endpoint is required")
	}

	if isHTTPProtocol(cfg.Protocol) && !hasHTTPScheme(cfg.Protocol, cfg.Endpoint) {
		return errors.Newf(errors.InvalidArgument,
			"Invalid parameter: Endpoint Reason: Endpoint must match the specified protocol (%s://)", cfg.Protocol)
	}

	if raw, ok := cfg.Attributes["FilterPolicy"]; ok {
		if _, err := validateFilterPolicy(raw); err != nil {
			return err
		}
	}

	return nil
}

// newSubscription builds a new subscription for cfg, pending with a confirmation
// token when the protocol requires confirmation.
func (m *Mock) newSubscription(td *topicData, cfg *driver.SubscriptionConfig) (driver.SubscriptionInfo, error) {
	attrs, err := subscriptionAttributes(cfg.Attributes)
	if err != nil {
		return driver.SubscriptionInfo{}, err
	}

	subID := idgen.GenerateID("sub-")
	arn := idgen.AWSARN("sns", arnRegion(td.info.ResourceID, m.opts.Region), m.opts.AccountID, cfg.TopicID+":"+subID)

	sub := driver.SubscriptionInfo{
		ID:         arn,
		TopicID:    cfg.TopicID,
		Protocol:   cfg.Protocol,
		Endpoint:   cfg.Endpoint,
		Status:     statusConfirmed,
		Attributes: attrs,
	}

	if requiresConfirmation(cfg.Protocol) {
		token, err := idgen.SNSConfirmationToken()
		if err != nil {
			return sub, errors.Newf(errors.Internal, "generate confirmation token: %v", err)
		}

		sub.Status = statusPending
		sub.ConfirmationToken = token
	}

	return sub, nil
}

// Unsubscribe removes a subscription from an SNS topic. A confirmed http(s)
// subscriber is sent an UnsubscribeConfirmation, as real SNS does.
func (m *Mock) Unsubscribe(ctx context.Context, subscriptionID string) error {
	all := m.topics.All()

	for name, td := range all {
		sub, found := td.subscriptions.Get(subscriptionID)
		if !found || !td.subscriptions.Delete(subscriptionID) {
			continue
		}

		_, _ = m.topics.Mutate(name, func(p **topicData) error {
			(*p).deleted++

			return nil
		})

		if isHTTPProtocol(sub.Protocol) && sub.Status == statusConfirmed {
			m.controlMessage(ctx, td, &sub, msgTypeUnsubscribe,
				baseURL(ctx, arnRegion(td.info.ResourceID, m.opts.Region)))
		}

		return nil
	}

	return errors.Newf(errors.NotFound, "subscription %q not found", subscriptionID)
}

// ListSubscriptions lists all subscriptions for an SNS topic.
func (m *Mock) ListSubscriptions(_ context.Context, topicID string) ([]driver.SubscriptionInfo, error) {
	td, ok := m.topics.Get(topicID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", topicID)
	}

	all := td.subscriptions.SortedValues()

	subs := make([]driver.SubscriptionInfo, 0, len(all))
	for _, s := range all {
		subs = append(subs, s)
	}

	return subs, nil
}

// Publish publishes a message to an SNS topic.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Publish(ctx context.Context, input driver.PublishInput) (*driver.PublishOutput, error) {
	td, ok := m.topics.Get(input.TopicID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", input.TopicID)
	}

	if input.Message == "" {
		return nil, errors.New(errors.InvalidArgument, "message is required")
	}

	// SNS messages must be UTF-8. Rejecting here keeps an invalid body from
	// being accepted and then dropped at SQS delivery.
	if !utf8.ValidString(input.Message) {
		return nil, errors.New(errors.InvalidArgument, "Invalid parameter: Message must be valid UTF-8")
	}

	if err := validateFIFOPublish(&td.info, &input); err != nil {
		return nil, err
	}

	if err := validateMessageStructure(&input); err != nil {
		return nil, err
	}

	// A FIFO topic with ContentBasedDeduplication enabled and no explicit
	// MessageDeduplicationId gets one derived here, exactly as real SNS does,
	// so fan-out to a FIFO SQS subscription (which requires a dedup id) is not
	// silently rejected downstream.
	if td.info.FifoTopic && input.MessageDeduplicationID == "" && td.info.ContentBasedDeduplication {
		input.MessageDeduplicationID = contentBasedDeduplicationID(input.Message)
	}

	msgID := idgen.GenerateID("msg-")

	attrs := make(map[string]string, len(input.Attributes))
	for k, v := range input.Attributes {
		attrs[k] = v
	}

	msg := publishedMessage{
		ID:         msgID,
		TopicID:    input.TopicID,
		Subject:    input.Subject,
		Message:    input.Message,
		Attributes: attrs,
	}

	var (
		ordinal int
		cur     *topicData
	)

	if found, _ := m.topics.Mutate(input.TopicID, func(p **topicData) error {
		t := *p
		t.messages = append(t.messages, msg)
		ordinal = len(t.messages)
		cur = t

		return nil
	}); !found {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", input.TopicID)
	}

	m.fanOutToSQS(ctx, cur, msgID, &input)
	m.fanOutToLambda(ctx, cur, msgID, &input)
	m.fanOutToHTTP(ctx, cur, msgID, &input)

	dims := map[string]string{"TopicName": input.TopicID}
	m.emitMetric(ctx, "NumberOfMessagesPublished", 1, "Count", dims)
	m.emitMetric(ctx, "PublishSize", float64(len(input.Message)), "Bytes", dims)

	out := &driver.PublishOutput{MessageID: msgID}
	if cur.info.FifoTopic {
		out.SequenceNumber = fifoSequenceNumber(ordinal)
	}

	return out, nil
}

// fifoSequenceNumber renders a FIFO topic's per-message sequence number. Real
// SNS returns a large, monotonically increasing 128-bit numeric string per
// message; the message ordinal (persisted with the message log, so it survives
// snapshot/restore) supplies the monotonicity, zero-padded to the width SNS
// uses so a client parsing or comparing it as a big integer behaves the same.
func fifoSequenceNumber(ordinal int) string {
	return fmt.Sprintf("%020d", ordinal)
}

// PublishExternal publishes a raw message to the topic identified by its ARN,
// fanning it out to the topic's subscriptions. It backs cross-service event
// delivery (e.g. S3 -> SNS notifications). An unknown topic is a no-op so a
// stale target never fails the caller.
func (m *Mock) PublishExternal(ctx context.Context, topicARN, message string) error {
	name := arnResource(topicARN)
	if _, ok := m.topics.Get(name); !ok {
		return nil
	}

	_, err := m.Publish(ctx, driver.PublishInput{TopicID: name, Message: message})

	return err
}

// arnResource returns the resource segment (after the last colon) of an ARN,
// e.g. the topic name of arn:aws:sns:us-east-1:000000000000:my-topic.
func arnResource(arn string) string {
	if i := strings.LastIndexByte(arn, ':'); i >= 0 {
		return arn[i+1:]
	}

	return arn
}

// validateFIFOPublish enforces the two FIFO-topic Publish requirements real SNS
// rejects when missing: every message to a FIFO topic must carry a
// MessageGroupId, and it must carry a MessageDeduplicationId unless the topic
// has ContentBasedDeduplication enabled (in which case SNS derives one from the
// message body). Standard topics accept MessageGroupId optionally (forwarded to
// SQS standard subscriptions for fair-queue routing) and never require dedup ids,
// so this only applies to FIFO topics.
func validateFIFOPublish(info *driver.TopicInfo, input *driver.PublishInput) error {
	if !info.FifoTopic {
		return nil
	}

	if input.MessageGroupID == "" {
		return errors.New(errors.InvalidArgument,
			"Invalid parameter: The MessageGroupId parameter is required for FIFO topics")
	}

	if input.MessageDeduplicationID == "" && !info.ContentBasedDeduplication {
		return errors.New(errors.InvalidArgument,
			"Invalid parameter: The topic should either have ContentBasedDeduplication set, "+
				"or the Publish request should provide a MessageDeduplicationId")
	}

	return nil
}

// validateMessageStructure enforces the SNS rules for a MessageStructure=json
// publish: only "json" is accepted, the message must parse as a JSON object of
// string values, and it must carry a "default" entry (used for any protocol
// without a specific key). An empty structure leaves the message unchanged.
func validateMessageStructure(input *driver.PublishInput) error {
	if input.MessageStructure == "" {
		return nil
	}

	if input.MessageStructure != messageStructureJSON {
		return errors.New(errors.InvalidArgument, "Invalid parameter: Invalid message structure. Must be json")
	}

	parsed, ok := parseStructuredMessage(input.Message)
	if !ok {
		return errors.New(errors.InvalidArgument,
			"Invalid parameter: Message Structure - JSON message body failed to parse")
	}

	if _, ok := parsed[defaultProtocolKey]; !ok {
		return errors.New(errors.InvalidArgument,
			"Invalid parameter: Message Structure - No default entry in JSON message body")
	}

	return nil
}

// parseStructuredMessage decodes a MessageStructure=json body into its
// per-protocol string map. It reports false when the body is not a JSON object
// of strings.
func parseStructuredMessage(message string) (map[string]string, bool) {
	var parsed map[string]string
	if err := json.Unmarshal([]byte(message), &parsed); err != nil {
		return nil, false
	}

	return parsed, true
}

// resolveProtocolMessage returns the body a subscriber of the given protocol
// receives. For a MessageStructure=json publish it selects the protocol-specific
// entry, falling back to "default"; otherwise the raw message is returned as-is.
func resolveProtocolMessage(input *driver.PublishInput, protocol string) string {
	if input.MessageStructure != messageStructureJSON {
		return input.Message
	}

	parsed, ok := parseStructuredMessage(input.Message)
	if !ok {
		return input.Message
	}

	if v, present := parsed[protocol]; present {
		return v
	}

	return parsed[defaultProtocolKey]
}

// fanOutToSQS delivers a published message to every SQS-protocol subscription
// on the topic, wrapping it in the SNS notification envelope real SNS uses.
func (m *Mock) fanOutToSQS(ctx context.Context, td *topicData, msgID string, input *driver.PublishInput) {
	if m.sqs == nil {
		return
	}

	message := resolveProtocolMessage(input, protocolSQS)

	for _, sub := range td.subscriptions.All() {
		if sub.Protocol != protocolSQS || sub.Endpoint == "" {
			continue
		}

		// A filter policy gates delivery: the message reaches the subscriber
		// only when its attributes (or body) satisfy the policy.
		if !subscriptionAccepts(&sub, input) {
			continue
		}

		// With raw message delivery enabled, SNS strips its metadata and sends
		// the published message body as-is instead of the Notification envelope.
		body := message

		var attrs map[string]qdriver.MessageAttributeValue

		if rawDeliveryEnabled(&sub) {
			attrs = sqsMessageAttributes(input)
		} else {
			envelope, err := m.notificationEnvelope(td, msgID, input, message, sub.ID)
			if err != nil {
				continue
			}

			body = envelope
		}

		m.deliverToSQS(ctx, sub.Endpoint, body, td.info.ResourceID, input, attrs)
	}
}

// fanOutToLambda invokes every lambda-protocol subscription on the topic,
// wrapping the published message in the SNS -> Lambda Records event real AWS
// delivers. A nil invoker skips delivery gracefully.
func (m *Mock) fanOutToLambda(ctx context.Context, td *topicData, msgID string, input *driver.PublishInput) {
	if m.lambda == nil {
		return
	}

	message := resolveProtocolMessage(input, protocolLambda)

	for _, sub := range td.subscriptions.All() {
		if sub.Protocol != protocolLambda || sub.Endpoint == "" {
			continue
		}

		// A filter policy gates delivery exactly as on the SQS path.
		if !subscriptionAccepts(&sub, input) {
			continue
		}

		event := map[string]any{
			"Records": []any{
				map[string]any{
					"EventSource":          "aws:sns",
					"EventVersion":         "1.0",
					"EventSubscriptionArn": sub.ID,
					"Sns":                  m.notificationEnvelopeMap(td, msgID, input, message, sub.ID),
				},
			},
		}

		payload, err := json.Marshal(event)
		if err != nil {
			continue
		}

		m.deliverToLambda(ctx, sub.Endpoint, payload, input)
	}
}

// deliverToLambda invokes one lambda-protocol subscription, recording an SNS
// delivery/failure metric so a broken target is observable rather than a silent
// drop (mirrors deliverToSQS).
func (m *Mock) deliverToLambda(ctx context.Context, functionARN string, payload []byte, input *driver.PublishInput) {
	err := m.lambda.InvokeExternal(ctx, functionARN, payload)

	metric := metricNotificationsDelivered
	if err != nil {
		metric = metricNotificationsFailed
	}

	m.emitMetric(ctx, metric, 1, "Count", map[string]string{"TopicName": input.TopicID})
}

// deliverToSQS fans one message out to a single SQS subscription, carrying the
// publish's FIFO group/dedup ids so a FIFO queue accepts it. A delivery failure
// is recorded as an SNS metric rather than swallowed, so a real misconfiguration
// (e.g. a FIFO target without a group id) is observable instead of a silent drop.
func (m *Mock) deliverToSQS(
	ctx context.Context, queueARN, body, topicARN string, input *driver.PublishInput,
	attrs map[string]qdriver.MessageAttributeValue,
) {
	err := m.sqs.DeliverFromService(
		ctx, queueARN, body, input.MessageGroupID, input.MessageDeduplicationID, snsServicePrincipal, topicARN, attrs)

	metric := metricNotificationsDelivered
	if err != nil {
		metric = metricNotificationsFailed
	}

	m.emitMetric(ctx, metric, 1, "Count", map[string]string{"TopicName": input.TopicID})
}

// notificationEnvelope builds the SNS Notification JSON that wraps a published
// message for a non-raw SQS subscription.
func (m *Mock) notificationEnvelope(
	td *topicData, msgID string, input *driver.PublishInput, message, subARN string,
) (string, error) {
	body, err := json.Marshal(m.notificationEnvelopeMap(td, msgID, input, message, subARN))
	if err != nil {
		return "", err
	}

	return string(body), nil
}

// notificationEnvelopeMap builds the SNS Notification object (Type=Notification,
// MessageId, TopicArn, Message, Timestamp, optional Subject/MessageAttributes)
// shared by the SQS envelope and the Sns field of the Lambda Records event.
func (m *Mock) notificationEnvelopeMap(
	td *topicData, msgID string, input *driver.PublishInput, message, subARN string,
) map[string]any {
	env := map[string]any{
		"Type":             "Notification",
		"MessageId":        msgID,
		"TopicArn":         td.info.ResourceID,
		"Message":          message,
		"Timestamp":        m.opts.Clock.Now().UTC().Format(time.RFC3339),
		"SignatureVersion": "1",
		"Signature":        "Q2xvdWRFbXVFeGFtcGxlU2lnbmF0dXJl",
		"SigningCertURL": "https://sns." + arnRegion(td.info.ResourceID, m.opts.Region) +
			".amazonaws.com/SimpleNotificationService-cloudemu.pem",
		"UnsubscribeURL": "https://sns." + arnRegion(td.info.ResourceID, m.opts.Region) +
			".amazonaws.com/?Action=Unsubscribe&SubscriptionArn=" + subARN,
	}

	// Subject is optional: real SNS omits the field entirely when the message was
	// published without one, so consumers presence-check rather than see "".
	if input.Subject != "" {
		env["Subject"] = input.Subject
	}

	// Real SNS carries publish MessageAttributes into the SQS envelope as
	// {name: {"Type": <DataType>, "Value": v}}; preserve the DataType end-to-end.
	if len(input.AttributeEntries) > 0 || len(input.Attributes) > 0 {
		env["MessageAttributes"] = envelopeAttributes(input)
	}

	return env
}

// envelopeAttributes renders the publish's message attributes into the
// {name: {"Type": DataType, "Value": v}} shape SNS puts on the SQS envelope. It
// prefers the typed AttributeEntries (preserving Number/Binary), falling back to
// the flat string attributes as "String" for non-SNS publishes.
func envelopeAttributes(input *driver.PublishInput) map[string]any {
	if len(input.AttributeEntries) > 0 {
		out := make(map[string]any, len(input.AttributeEntries))
		for k, e := range input.AttributeEntries {
			out[k] = map[string]string{"Type": defaultDataType(e.DataType), "Value": e.Value}
		}

		return out
	}

	out := make(map[string]any, len(input.Attributes))
	for k, v := range input.Attributes {
		out[k] = map[string]string{"Type": messageAttrTypeString, "Value": v}
	}

	return out
}

// contentBasedDeduplicationID derives the FIFO MessageDeduplicationId SNS
// computes for a publish when the topic has ContentBasedDeduplication enabled:
// the hex-encoded SHA-256 hash of the message body, matching real SNS/SQS
// content-based dedup (and mirroring providers/aws/sqs's own derivation so the
// two stay consistent).
func contentBasedDeduplicationID(message string) string {
	sum := sha256.Sum256([]byte(message))

	return hex.EncodeToString(sum[:])
}

// defaultDataType returns dt, or "String" when dt is empty.
func defaultDataType(dt string) string {
	if dt == "" {
		return messageAttrTypeString
	}

	return dt
}

// sqsMessageAttributes maps the publish's message attributes onto SQS message
// attributes for a raw-delivery subscription, as real SNS does: String, Number
// and Binary keep their DataType (a Binary value arrives base64-encoded and is
// delivered as bytes). It prefers the typed entries and falls back to the flat
// string attributes as String. nil when the publish carried none.
func sqsMessageAttributes(input *driver.PublishInput) map[string]qdriver.MessageAttributeValue {
	if len(input.AttributeEntries) > 0 {
		out := make(map[string]qdriver.MessageAttributeValue, len(input.AttributeEntries))

		for k, e := range input.AttributeEntries {
			out[k] = toSQSAttribute(e)
		}

		return out
	}

	if len(input.Attributes) == 0 {
		return nil
	}

	out := make(map[string]qdriver.MessageAttributeValue, len(input.Attributes))
	for k, v := range input.Attributes {
		out[k] = qdriver.MessageAttributeValue{DataType: messageAttrTypeString, StringValue: v}
	}

	return out
}

func toSQSAttribute(e driver.MessageAttribute) qdriver.MessageAttributeValue {
	dt := defaultDataType(e.DataType)

	if strings.HasPrefix(dt, "Binary") {
		raw, err := base64.StdEncoding.DecodeString(e.Value)
		if err != nil {
			raw = []byte(e.Value)
		}

		return qdriver.MessageAttributeValue{DataType: dt, BinaryValue: raw}
	}

	return qdriver.MessageAttributeValue{DataType: dt, StringValue: e.Value}
}
