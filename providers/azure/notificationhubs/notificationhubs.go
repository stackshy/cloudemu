// Package notificationhubs provides an in-memory mock implementation of Azure Notification Hubs.
package notificationhubs

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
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

// Mock is an in-memory mock implementation of Azure Notification Hubs.
type Mock struct {
	containers.Reporter

	// mu guards the topic lifecycle: which topics exist and every topicData.info.
	// It also makes read-modify-write updates of the Azure stores atomic.
	mu         sync.RWMutex
	topics     *memstore.Store[*topicData]
	opts       *config.Options
	monitoring mondriver.Monitoring

	// Azure-only state (AzureNotificationHubs optional capability): namespace
	// SKU, Shared Access authorization rules and data-plane registrations.
	nsMeta        *memstore.Store[driver.AzureNamespaceMeta]
	sasRules      *memstore.Store[driver.AzureSASRule]
	registrations *memstore.Store[driver.AzureRegistration]
	pnsCreds      *memstore.Store[string]

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, topicName string, metrics map[string]float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(metrics))

	for name, value := range metrics {
		data = append(data, mondriver.MetricDatum{
			Namespace:  "Microsoft.NotificationHubs/namespaces",
			MetricName: name,
			Value:      value,
			Unit:       "Count", // every metric here is a Count in Azure Monitor
			Dimensions: map[string]string{"topicName": topicName},
			Timestamp:  now,
		})
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

// New creates a new Notification Hubs mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:        writes,
		topics:        memstore.New[*topicData](counted),
		opts:          opts,
		nsMeta:        memstore.New[driver.AzureNamespaceMeta](counted),
		sasRules:      memstore.New[driver.AzureSASRule](counted),
		registrations: memstore.New[driver.AzureRegistration](counted),
		pnsCreds:      memstore.New[string](counted),
	}
}

// CreateTopic creates a notification hub namespace, or a hub when the name is
// "{namespace}/{hub}". A hub needs its namespace to exist in the same scope,
// and a namespace name belongs to one resource group across the estate.
func (m *Mock) CreateTopic(_ context.Context, cfg driver.TopicConfig) (*driver.TopicInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	if !strings.Contains(cfg.Name, hubSep) {
		if err := checkNamespaceName(cfg.Name); err != nil {
			return nil, err
		}

		if cfg.Region == "" {
			return nil, errors.New(errors.InvalidArgument, "location is required")
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkParentLocked(&cfg); err != nil {
		return nil, err
	}

	if td, ok := m.getTopic(cfg.Name); ok {
		if !inScope(td.info.Scope, cfg.Scope) {
			return nil, nameTaken(cfg.Name)
		}

		return nil, errors.Newf(errors.AlreadyExists, "topic %q already exists", cfg.Name)
	}

	td := &topicData{
		info: driver.TopicInfo{
			ID:          idgen.GenerateID("topic-"),
			Name:        cfg.Name,
			Scope:       cfg.Scope,
			ResourceID:  m.resourceID(&cfg),
			DisplayName: cfg.DisplayName,
			Tags:        cloneTags(cfg.Tags),
			Region:      cfg.Region,
		},
		subscriptions: memstore.New[driver.SubscriptionInfo](memstore.WithCounter(m.writes)),
	}

	m.topics.Set(topicKey(cfg.Name), td)
	m.seedDefaultRules(cfg.Name)

	return td.snapshotInfo(), nil
}

// checkParentLocked rejects a hub whose namespace does not exist in its scope.
func (m *Mock) checkParentLocked(cfg *driver.TopicConfig) error {
	namespace, _, isHub := strings.Cut(cfg.Name, hubSep)
	if !isHub {
		return nil
	}

	if ns, ok := m.getTopic(namespace); ok && inScope(ns.info.Scope, cfg.Scope) {
		return nil
	}

	return errors.Newf(errors.NotFound,
		"Can not perform requested operation on nested resource. Parent resource '%s' not found.", namespace)
}

func (m *Mock) resourceID(cfg *driver.TopicConfig) string {
	rg := cfg.Scope.ResourceGroup
	if rg == "" {
		rg = "rg-default"
	}

	sub := cfg.Scope.Subscription
	if sub == "" {
		sub = m.opts.AccountID
	}

	namespace, hub, isHub := strings.Cut(cfg.Name, hubSep)

	id := idgen.AzureID(sub, rg, "Microsoft.NotificationHubs", "namespaces", namespace)
	if isHub {
		id += "/notificationHubs/" + hub
	}

	return id
}

// DeleteTopic deletes a hub, or a namespace with every hub under it, along
// with their authorization rules, PNS credentials and device registrations.
func (m *Mock) DeleteTopic(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.armID(id))

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.getTopic(id); !ok {
		return errors.Newf(errors.NotFound, "topic %q not found", id)
	}

	m.dropLocked(topicKey(id))

	return nil
}

// dropLocked removes the topic stored under key, any hub nested under it, and
// the Azure-only state they own. The caller holds the write lock.
func (m *Mock) dropLocked(key string) {
	hubs := key + hubSep

	owned := func(k string) bool {
		resource, _, _ := strings.Cut(k, sasCompositeSep)

		return resource == key || strings.HasPrefix(resource, hubs)
	}

	deleteWhere(m.topics, owned)
	deleteWhere(m.nsMeta, owned)
	deleteWhere(m.pnsCreds, owned)
	deleteWhere(m.sasRules, owned)
	deleteWhere(m.registrations, owned)
}

func deleteWhere[V any](s *memstore.Store[V], match func(string) bool) {
	for _, k := range s.Keys() {
		if match(k) {
			s.Delete(k)
		}
	}
}

// Purge deletes every namespace and hub created in
// subscription/resourceGroup, with their namespace metadata, authorization
// rules, PNS credentials and device registrations. It backs the ARM
// resource-group delete cascade; an unscoped topic is never selected.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for key, td := range m.topics.All() {
		if td.info.Scope.InResourceGroup(in.Subscription, in.ResourceGroup) {
			m.dropLocked(key)
		}
	}

	return nil
}

// GetTopic retrieves information about a notification hub.
func (m *Mock) GetTopic(_ context.Context, id string) (*driver.TopicInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, ok := m.getTopic(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", id)
	}

	return td.snapshotInfo(), nil
}

// GetTopicInScope returns the namespace or hub named name when it lives in filter.
func (m *Mock) GetTopicInScope(_ context.Context, name string, filter scope.Scope) (*driver.TopicInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, ok := m.getTopic(name)
	if !ok || !inScope(td.info.Scope, filter) {
		path := "namespaces/" + strings.Replace(name, hubSep, "/notificationHubs/", 1)

		return nil, errors.Newf(errors.NotFound, "The Resource 'Microsoft.NotificationHubs/%s' under resource group '%s' was not found. "+
			"For more details please go to https://aka.ms/ARMResourceNotFoundFix", path, filter.ResourceGroup)
	}

	return td.snapshotInfo(), nil
}

// CheckParent refuses a request for something below the namespace or hub named
// name when that is not in filter.
func (m *Mock) CheckParent(_ context.Context, name string, filter scope.Scope) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if td, ok := m.getTopic(name); ok && inScope(td.info.Scope, filter) {
		return nil
	}

	return errors.NewReasonf(errors.NotFound, "ParentResourceNotFound",
		"Can not perform requested operation on nested resource. Parent resource '%s' not found.", name)
}

// ListTopics lists all notification hubs visible under the given scope filter.
func (m *Mock) ListTopics(_ context.Context, filter scope.Scope) ([]driver.TopicInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.topics.SortedValues()

	topics := make([]driver.TopicInfo, 0, len(all))

	for _, td := range all {
		if inScope(td.info.Scope, filter) {
			topics = append(topics, *td.snapshotInfo())
		}
	}

	return topics, nil
}

// UpdateTopic replaces the mutable fields of an existing topic: a nil Tags map
// or an empty DisplayName keeps the stored value. The scope and the region are
// fixed at create time, as in ARM, so a config naming another resource group is
// AlreadyExists and one naming another region is FailedPrecondition.
func (m *Mock) UpdateTopic(_ context.Context, cfg driver.TopicConfig) (*driver.TopicInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out *driver.TopicInfo

	found, err := m.topics.Mutate(topicKey(cfg.Name), func(p **topicData) error {
		td := *p

		if !inScope(td.info.Scope, cfg.Scope) {
			return nameTaken(cfg.Name)
		}

		if err := checkRegion(&td.info, cfg.Region); err != nil {
			return err
		}

		if cfg.DisplayName != "" {
			td.info.DisplayName = cfg.DisplayName
		}

		if cfg.Tags != nil {
			td.info.Tags = cloneTags(cfg.Tags)
		}

		if td.info.Scope.IsZero() {
			td.info.Scope = cfg.Scope
		}

		if td.info.Region == "" {
			td.info.Region = cfg.Region
		}

		out = td.snapshotInfo()

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", cfg.Name)
	}

	return out, err
}

// Subscribe creates a subscription to a notification hub.
func (m *Mock) Subscribe(_ context.Context, cfg driver.SubscriptionConfig) (*driver.SubscriptionInfo, error) {
	td, ok := m.getTopic(cfg.TopicID)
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
	resourceID := fmt.Sprintf("%s/subscriptions/%s", m.topicResourceID(td), subID)

	sub := driver.SubscriptionInfo{
		ID:       resourceID,
		TopicID:  cfg.TopicID,
		Protocol: cfg.Protocol,
		Endpoint: cfg.Endpoint,
		Status:   "confirmed",
	}

	td.subscriptions.Set(resourceID, sub)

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

// ListSubscriptions lists all subscriptions for a notification hub.
func (m *Mock) ListSubscriptions(_ context.Context, topicID string) ([]driver.SubscriptionInfo, error) {
	td, ok := m.getTopic(topicID)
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

// Publish publishes a message to a notification hub.
//
//nolint:gocritic // input matches the driver method.
func (m *Mock) Publish(ctx context.Context, input driver.PublishInput) (*driver.PublishOutput, error) {
	key := topicKey(input.TopicID)
	if !m.topics.Has(key) {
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

	_, _ = m.topics.Mutate(key, func(p **topicData) error {
		(*p).messages = append((*p).messages, publishedMessage{
			ID:         msgID,
			TopicID:    input.TopicID,
			Subject:    input.Subject,
			Message:    input.Message,
			Attributes: attrs,
		})

		return nil
	})

	m.emitMetric(ctx, input.TopicID, map[string]float64{"OutgoingNotifications": 1})

	return &driver.PublishOutput{MessageID: msgID}, nil
}
