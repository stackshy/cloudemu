package servicebus

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.AzureSubscriptions = (*Mock)(nil)

// subscriptionRecord is a stored topic subscription. Its messages are in the
// store at URL, those it dead-letters in the one at DeadLetterURL.
type subscriptionRecord struct {
	URL           string
	DeadLetterURL string
	Settings      driver.AzureSubscriptionSettings
	Rules         map[string]*driver.AzureRuleSettings
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (m *Mock) subscription(ctx context.Context, name string, rec *subscriptionRecord) *driver.AzureSubscription {
	return &driver.AzureSubscription{
		Name: name, URL: rec.URL, DeadLetterURL: rec.DeadLetterURL, Settings: rec.Settings.Clone(),
		Counts: m.entityCounts(ctx, rec.URL, rec.DeadLetterURL), CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	}
}

// getTopicRecord returns the stored topic, or topic not found when it or its
// namespace is missing. It is shared and read-only.
func (m *Mock) getTopicRecord(ns driver.AzureNamespaceRef, topic string) (*topicRecord, error) {
	st, err := m.getNamespace(ns)
	if err != nil {
		return nil, topicNotFound(topic)
	}

	rec, ok := st.Topics[topic]
	if !ok {
		return nil, topicNotFound(topic)
	}

	return rec, nil
}

// editTopic is editNamespace for a topic. A missing namespace reads as a
// missing topic.
func (m *Mock) editTopic(ns driver.AzureNamespaceRef, topic string, fn func(ns *namespaceState, t *topicRecord) error) error {
	found := false

	err := m.editNamespace(ns, func(st *namespaceState) error {
		rec, ok := st.Topics[topic]
		if !ok {
			return topicNotFound(topic)
		}

		found = true

		return fn(st, rec)
	})
	if err != nil && !found {
		return topicNotFound(topic)
	}

	return err
}

// PutSubscription creates a subscription with its message stores and the
// $Default rule, or replaces its settings and keeps its messages and rules.
func (m *Mock) PutSubscription(
	ctx context.Context, ns driver.AzureNamespaceRef, topic, name string, in *driver.AzureSubscriptionSettings,
) (*driver.AzureSubscription, error) {
	if !validSubscriptionName(name) {
		return nil, badRequest("The subscription name '%s' is invalid. %s", name, invalidSubRuleNameMsg)
	}

	var out *driver.AzureSubscription

	err := m.editTopic(ns, topic, func(st *namespaceState, t *topicRecord) error {
		settings := in.Clone()
		rec, existed := t.Subs[name]

		if err := checkSubscriptionLimits(&settings, rec); err != nil {
			return err
		}

		fillSubscriptionDefaults(&settings)

		now := m.opts.Clock.Now().UTC()

		// Duplicate detection is a topic-level property: the store inherits it,
		// so a MessageId published twice arrives once per subscription.
		cfg := &driver.QueueConfig{
			Name:                       st.Name + "/" + topic + "/" + subscriptionSegment + "/" + name,
			VisibilityTimeout:          lockDurationSeconds(settings.LockDuration),
			DeadLetterOnExpiration:     settings.DeadLetteringOnExpiration,
			RequiresDuplicateDetection: t.Settings.RequiresDuplicateDetection,
			DuplicateDetectionWindow:   dupDetectionWindow(t.Settings.DuplicateDetectionHistoryTimeWindow),
			RequiresSession:            settings.RequiresSession,
		}

		if !existed {
			rec = &subscriptionRecord{
				Rules: map[string]*driver.AzureRuleSettings{defaultRuleName: normalizeRule(&driver.AzureRuleSettings{})}, CreatedAt: now,
			}
			t.Subs[name] = rec
		}

		var err error

		rec.URL, rec.DeadLetterURL, err = m.putStores(ctx, rec.URL, rec.DeadLetterURL, cfg, int(settings.MaxDeliveryCount))
		if err != nil {
			return err
		}

		rec.Settings, rec.UpdatedAt = settings, now
		out = m.subscription(ctx, name, rec)

		return nil
	})

	return out, err
}

// GetSubscription returns a subscription with its live message counts.
func (m *Mock) GetSubscription(
	ctx context.Context, ns driver.AzureNamespaceRef, topic, name string,
) (*driver.AzureSubscription, error) {
	rec, err := m.getSubscriptionRecord(&driver.AzureSubscriptionRef{Namespace: ns, Topic: topic, Name: name})
	if err != nil {
		return nil, err
	}

	return m.subscription(ctx, name, rec), nil
}

// getSubscriptionRecord returns the stored subscription, or subscription not
// found when it or a parent is missing. It is shared and read-only.
func (m *Mock) getSubscriptionRecord(sub *driver.AzureSubscriptionRef) (*subscriptionRecord, error) {
	t, err := m.getTopicRecord(sub.Namespace, sub.Topic)
	if err != nil {
		return nil, subscriptionNotFound(sub.Name)
	}

	rec, ok := t.Subs[sub.Name]
	if !ok {
		return nil, subscriptionNotFound(sub.Name)
	}

	return rec, nil
}

func subscriptionNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "subscription not found: %s", name)
}

// ListSubscriptions lists the subscriptions of a topic by name.
func (m *Mock) ListSubscriptions(ctx context.Context, ns driver.AzureNamespaceRef, topic string) ([]driver.AzureSubscription, error) {
	t, err := m.getTopicRecord(ns, topic)
	if err != nil {
		return nil, err
	}

	out := make([]driver.AzureSubscription, 0, len(t.Subs))
	for _, name := range slices.Sorted(maps.Keys(t.Subs)) {
		out = append(out, *m.subscription(ctx, name, t.Subs[name]))
	}

	return out, nil
}

// DeleteSubscription deletes a subscription with its rules and messages.
func (m *Mock) DeleteSubscription(ctx context.Context, ns driver.AzureNamespaceRef, topic, name string) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ns.Subscription, ns.ResourceGroup, "Microsoft.ServiceBus/namespaces/topics/subscriptions",
		ns.Name, topic, name)

	err = m.editTopic(ns, topic, func(_ *namespaceState, t *topicRecord) error {
		rec, ok := t.Subs[name]
		if !ok {
			return nil
		}

		existed = true

		delete(t.Subs, name)
		m.deleteStores(ctx, rec.URL, rec.DeadLetterURL)

		return nil
	})

	return existed, err
}

func fillSubscriptionDefaults(s *driver.AzureSubscriptionSettings) {
	s.LockDuration = cmp.Or(s.LockDuration, defaultLockDuration)
	s.DefaultMessageTimeToLive = cmp.Or(s.DefaultMessageTimeToLive, maxTimeToLive)
	s.MaxDeliveryCount = cmp.Or(s.MaxDeliveryCount, defaultMaxDeliveryCount)
	s.AutoDeleteOnIdle = cmp.Or(s.AutoDeleteOnIdle, maxTimeToLive)

	if s.EnableBatchedOperations == nil {
		s.EnableBatchedOperations = ptrOf(true)
	}

	if s.DeadLetteringOnFilterError == nil {
		s.DeadLetteringOnFilterError = ptrOf(true)
	}
}

func checkSubscriptionLimits(s *driver.AzureSubscriptionSettings, existing *subscriptionRecord) error {
	if err := checkEntityLimits(&entityLimits{
		status: &s.Status, lockDuration: s.LockDuration, autoDeleteOnIdle: s.AutoDeleteOnIdle,
		maxDeliveryCount: s.MaxDeliveryCount,
	}); err != nil || existing == nil {
		return err
	}

	return checkFixed("Subscription", propRequiresSession, existing.Settings.RequiresSession, s.RequiresSession)
}
