// Package fcm provides an in-memory mock implementation of GCP Firebase Cloud Messaging.
package fcm

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements driver.Notification.
var _ driver.Notification = (*Mock)(nil)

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
}

// Mock is an in-memory mock implementation of GCP Firebase Cloud Messaging.
type Mock struct {
	topics     *memstore.Store[*topicData]
	opts       *config.Options
	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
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
			Namespace:  "fcm.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       "1", // every metric here is a count, unit "1" in Cloud Monitoring
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	})
}

// New creates a new FCM mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		topics: memstore.New[*topicData](counted),
		opts:   opts,
	}
}

// CreateTopic creates a new FCM topic.
func (m *Mock) CreateTopic(_ context.Context, cfg driver.TopicConfig) (*driver.TopicInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	selfLink := idgen.GCPID(m.opts.ProjectID, "topics", cfg.Name)

	if m.topics.Has(cfg.Name) {
		return nil, errors.Newf(errors.AlreadyExists, "topic %q already exists", cfg.Name)
	}

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	info := driver.TopicInfo{
		ID:                idgen.GenerateID("topic-"),
		Name:              cfg.Name,
		Scope:             cfg.Scope,
		ResourceID:        selfLink,
		DisplayName:       cfg.DisplayName,
		SubscriptionCount: 0,
		Tags:              tags,
	}

	td := &topicData{
		info:          info,
		subscriptions: memstore.New[driver.SubscriptionInfo](memstore.WithCounter(m.writes)),
	}

	m.topics.Set(cfg.Name, td)

	result := info

	return &result, nil
}

// DeleteTopic deletes an FCM topic by name.
func (m *Mock) DeleteTopic(_ context.Context, id string) error {
	if !m.topics.Delete(id) {
		return errors.Newf(errors.NotFound, "topic %q not found", id)
	}

	return nil
}

// GetTopic retrieves information about an FCM topic.
func (m *Mock) GetTopic(_ context.Context, id string) (*driver.TopicInfo, error) {
	td, ok := m.topics.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", id)
	}

	result := td.info
	result.SubscriptionCount = td.subscriptions.Len()

	return &result, nil
}

// ListTopics lists all FCM topics visible under the given scope filter.
func (m *Mock) ListTopics(_ context.Context, filter scope.Scope) ([]driver.TopicInfo, error) {
	all := m.topics.SortedValues()

	topics := make([]driver.TopicInfo, 0, len(all))

	for _, td := range all {
		if !td.info.Scope.Matches(filter) {
			continue
		}

		info := td.info
		info.SubscriptionCount = td.subscriptions.Len()
		topics = append(topics, info)
	}

	return topics, nil
}

// UpdateTopic replaces the mutable fields of an existing topic, using ARM
// CreateOrUpdate-on-existing semantics (display name and tags come from the
// request; identity is preserved).
func (m *Mock) UpdateTopic(_ context.Context, cfg driver.TopicConfig) (*driver.TopicInfo, error) {
	var result driver.TopicInfo

	found, _ := m.topics.Mutate(cfg.Name, func(p **topicData) error {
		td := *p

		if cfg.DisplayName != "" {
			td.info.DisplayName = cfg.DisplayName
		}

		if cfg.Tags != nil {
			td.info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			td.info.Scope = cfg.Scope
		}

		result = td.Clone().info
		result.SubscriptionCount = td.subscriptions.Len()

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", cfg.Name)
	}

	return &result, nil
}

// Subscribe creates a subscription to an FCM topic.
func (m *Mock) Subscribe(_ context.Context, cfg driver.SubscriptionConfig) (*driver.SubscriptionInfo, error) {
	td, ok := m.topics.Get(cfg.TopicID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", cfg.TopicID)
	}

	if cfg.Protocol == "" {
		return nil, errors.New(errors.InvalidArgument, "protocol is required")
	}

	if cfg.Endpoint == "" {
		return nil, errors.New(errors.InvalidArgument, "endpoint is required")
	}

	subID := idgen.GenerateID("sub-")
	selfLink := idgen.GCPID(m.opts.ProjectID, "subscriptions", subID)

	sub := driver.SubscriptionInfo{
		ID:       selfLink,
		TopicID:  cfg.TopicID,
		Protocol: cfg.Protocol,
		Endpoint: cfg.Endpoint,
		Status:   "confirmed",
	}

	td.subscriptions.Set(selfLink, sub)

	result := sub

	return &result, nil
}

// Unsubscribe removes a subscription.
func (m *Mock) Unsubscribe(_ context.Context, subscriptionID string) error {
	all := m.topics.All()

	for _, td := range all {
		if td.subscriptions.Delete(subscriptionID) {
			return nil
		}
	}

	return errors.Newf(errors.NotFound, "subscription %q not found", subscriptionID)
}

// ListSubscriptions lists all subscriptions for an FCM topic.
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

// Publish publishes a message to an FCM topic.
func (m *Mock) Publish(ctx context.Context, input driver.PublishInput) (*driver.PublishOutput, error) {
	if !m.topics.Has(input.TopicID) {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", input.TopicID)
	}

	if input.Message == "" {
		return nil, errors.New(errors.InvalidArgument, "message is required")
	}

	msgID := idgen.GenerateID("msg-")

	attrs := make(map[string]string, len(input.Attributes))
	for k, v := range input.Attributes {
		attrs[k] = v
	}

	_, _ = m.topics.Mutate(input.TopicID, func(p **topicData) error {
		(*p).messages = append((*p).messages, publishedMessage{
			ID:         msgID,
			TopicID:    input.TopicID,
			Subject:    input.Subject,
			Message:    input.Message,
			Attributes: attrs,
		})

		return nil
	})

	m.emitMetric(ctx, "message_count", 1, map[string]string{"topic_name": input.TopicID})

	return &driver.PublishOutput{MessageID: msgID}, nil
}

// CheckMessageTarget implements driver.GCPMessages.
func (*Mock) CheckMessageTarget(_ context.Context, token, topic, condition string) error {
	targets := 0

	for _, t := range []string{token, topic, condition} {
		if t != "" {
			targets++
		}
	}

	switch {
	case targets == 0:
		return errors.NewReason(errors.InvalidArgument, "INVALID_ARGUMENT", "exactly one of token, topic, condition is required")
	case targets > 1:
		return errors.NewReason(errors.InvalidArgument, "INVALID_ARGUMENT", "exactly one of token, topic, condition may be set")
	}

	return nil
}
