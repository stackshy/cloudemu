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

var _ driver.AzureTopics = (*Mock)(nil)

// topicRecord is a stored topic. It holds no messages: each subscription has
// its own store.
type topicRecord struct {
	Settings  driver.AzureTopicSettings
	Subs      map[string]*subscriptionRecord
	AuthRules map[string]*authRuleRecord
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (t *topicRecord) topic(name string) *driver.AzureTopic {
	return &driver.AzureTopic{
		Name: name, Settings: t.Settings.Clone(), SubscriptionCount: len(t.Subs), CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func (t *topicRecord) storeURLs() []string {
	urls := make([]string, 0, len(t.Subs))
	for _, s := range t.Subs {
		urls = append(urls, s.URL, s.DeadLetterURL)
	}

	return urls
}

func topicNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "topic not found: %s", name)
}

// PutTopic creates a topic, or replaces its settings and keeps its
// subscriptions.
func (m *Mock) PutTopic(
	ctx context.Context, ns driver.AzureNamespaceRef, name string, in *driver.AzureTopicSettings,
) (*driver.AzureTopic, error) {
	var out *driver.AzureTopic

	err := m.editNamespace(ns, func(st *namespaceState) error {
		if hasKeyFold(st.Queues, name) {
			return cerrors.Newf(cerrors.AlreadyExists, "entity already exists: %s", name)
		}

		settings := in.Clone()
		rec, existed := st.Topics[name]

		if err := cmp.Or(checkTopicTier(st, &settings), checkTopicLimits(&settings, rec)); err != nil {
			return err
		}

		fillTopicDefaults(&settings)

		if existed && len(rec.Subs) > 0 {
			if err := m.propagateTopicDupWindow(ctx, rec, settings.DuplicateDetectionHistoryTimeWindow); err != nil {
				return err
			}
		}

		now := m.opts.Clock.Now().UTC()

		if !existed {
			rec = &topicRecord{Subs: map[string]*subscriptionRecord{}, AuthRules: map[string]*authRuleRecord{}, CreatedAt: now}
			st.Topics[name] = rec
		}

		rec.Settings, rec.UpdatedAt = settings, now
		out = rec.topic(name)

		return nil
	})

	return out, err
}

type subWindowPrev struct {
	url        string
	windowSecs int
}

func (m *Mock) propagateTopicDupWindow(ctx context.Context, rec *topicRecord, windowISO string) error {
	windowSecs := int(dupDetectionWindow(windowISO) / time.Second)
	if windowSecs <= 0 {
		return nil
	}

	prevs := make([]subWindowPrev, 0, len(rec.Subs))

	for _, sub := range rec.Subs {
		qd, ok := m.queues.Get(sub.URL)
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "queue %q not found", sub.URL)
		}

		prevs = append(prevs, subWindowPrev{
			url:        sub.URL,
			windowSecs: int(qd.dupDetectionWindow / time.Second),
		})
	}

	return applyDupWindows(ctx, prevs, windowSecs, m.SetQueueAttributes)
}

func applyDupWindows(
	ctx context.Context, prevs []subWindowPrev, windowSecs int,
	set func(context.Context, string, map[string]int) error,
) error {
	updated := make([]subWindowPrev, 0, len(prevs))

	for _, prev := range prevs {
		if err := set(ctx, prev.url, map[string]int{attrDupDetectionWindow: windowSecs}); err != nil {
			for _, u := range updated {
				_ = set(ctx, u.url, map[string]int{attrDupDetectionWindow: u.windowSecs})
			}

			return err
		}

		updated = append(updated, prev)
	}

	return nil
}

// GetTopic returns a topic.
func (m *Mock) GetTopic(_ context.Context, ns driver.AzureNamespaceRef, name string) (*driver.AzureTopic, error) {
	st, err := m.getNamespace(ns)
	if err != nil {
		return nil, err
	}

	rec, ok := st.Topics[name]
	if !ok {
		return nil, topicNotFound(name)
	}

	return rec.topic(name), nil
}

// ListTopics lists the topics of a namespace by name.
func (m *Mock) ListTopics(_ context.Context, ns driver.AzureNamespaceRef) ([]driver.AzureTopic, error) {
	st, err := m.getNamespace(ns)
	if err != nil {
		return nil, err
	}

	out := make([]driver.AzureTopic, 0, len(st.Topics))
	for _, name := range slices.Sorted(maps.Keys(st.Topics)) {
		out = append(out, *st.Topics[name].topic(name))
	}

	return out, nil
}

// DeleteTopic deletes a topic with its subscriptions and their messages.
func (m *Mock) DeleteTopic(ctx context.Context, ns driver.AzureNamespaceRef, name string) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ns.Subscription, ns.ResourceGroup, "Microsoft.ServiceBus/namespaces/topics", ns.Name, name)

	err = m.editNamespace(ns, func(st *namespaceState) error {
		rec, ok := st.Topics[name]
		if !ok {
			return nil
		}

		existed = true

		delete(st.Topics, name)
		m.deleteStores(ctx, rec.storeURLs()...)

		return nil
	})

	return existed, err
}

// PublishToTopic sends a message to every subscription of the topic whose
// rules it matches. The time to live is the shortest of the message's, the
// topic's and the subscription's.
func (m *Mock) PublishToTopic(ctx context.Context, namespace, topic string, input *driver.SendMessageInput) error {
	rec, ok := m.findTopic(namespace, topic)
	if !ok {
		return topicNotFound(topic)
	}

	ttl := ttlSecondsFromISO(rec.Settings.DefaultMessageTimeToLive)
	if input.MessageTTLSeconds != nil {
		ttl = driver.ShorterTTL(ttl, *input.MessageTTLSeconds)
	}

	msg := filterMessage(input)

	for _, name := range slices.Sorted(maps.Keys(rec.Subs)) {
		sub := rec.Subs[name]
		if !rulesMatch(sub.Rules, msg) {
			continue
		}

		send := *input
		send.QueueURL = sub.URL
		send.MessageTTLSeconds = nil

		if secs := driver.ShorterTTL(ttl, ttlSecondsFromISO(sub.Settings.DefaultMessageTimeToLive)); secs > 0 {
			send.MessageTTLSeconds = &secs
		}

		if _, err := m.SendMessage(ctx, send); err != nil {
			return err
		}
	}

	return nil
}

func fillTopicDefaults(s *driver.AzureTopicSettings) {
	s.DefaultMessageTimeToLive = cmp.Or(s.DefaultMessageTimeToLive, maxTimeToLive)
	s.MaxSizeInMegabytes = cmp.Or(s.MaxSizeInMegabytes, defaultMaxSizeMB)
	s.AutoDeleteOnIdle = cmp.Or(s.AutoDeleteOnIdle, maxTimeToLive)
	s.DuplicateDetectionHistoryTimeWindow = cmp.Or(s.DuplicateDetectionHistoryTimeWindow, defaultDupDetectionISO)

	if s.EnableBatchedOperations == nil {
		s.EnableBatchedOperations = ptrOf(true)
	}
}

// checkTopicTier rejects topics on a Basic namespace and resolves the topic's
// maximum message size.
func checkTopicTier(ns *namespaceState, s *driver.AzureTopicSettings) error {
	if ns.SKU.Name == tierBasic {
		return tierError("Cannot operate on type Topic because the namespace '%s' is using '%s' tier.", ns.Name, tierBasic)
	}

	kb, err := resolveMaxMessageSize(ns, s.MaxMessageSizeInKilobytes)
	if err != nil {
		return err
	}

	s.MaxMessageSizeInKilobytes = kb

	return nil
}

func checkTopicLimits(s *driver.AzureTopicSettings, existing *topicRecord) error {
	if err := checkEntityLimits(&entityLimits{
		status: &s.Status, autoDeleteOnIdle: s.AutoDeleteOnIdle, dupWindow: s.DuplicateDetectionHistoryTimeWindow,
	}); err != nil || existing == nil {
		return err
	}

	return checkFixed("Topic", propRequiresDupDetect,
		existing.Settings.RequiresDuplicateDetection, s.RequiresDuplicateDetection)
}
