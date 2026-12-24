package eventgrid

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// defaultReceiveLockSeconds and defaultMaxDeliveryCount are the queue
	// settings a namespace subscription gets when the caller leaves them out.
	defaultReceiveLockSeconds = 60
	defaultMaxDeliveryCount   = 10

	// SettleAcknowledge removes received events from the queue.
	SettleAcknowledge = "acknowledge"
	// SettleRelease makes received events available again.
	SettleRelease = "release"
	// SettleReject removes received events (dead-lettering is not modeled).
	SettleReject = "reject"
	// SettleRenewLock extends the lock on received events.
	SettleRenewLock = "renewLock"
)

// QueuedEvent is one CloudEvent waiting in a namespace subscription's queue.
type QueuedEvent struct {
	Event         json.RawMessage
	EventType     string
	LockToken     string    `json:",omitempty"`
	DeliveryCount int       `json:",omitempty"`
	LockedUntil   time.Time `json:",omitzero"`
	AvailableAt   time.Time `json:",omitzero"`
}

// ReceivedEvent is an event handed to a receiver under a lock.
type ReceivedEvent struct {
	Event         json.RawMessage
	LockToken     string
	DeliveryCount int
}

// PublishedCloudEvent is a CloudEvent posted to a namespace topic.
type PublishedCloudEvent struct {
	Raw  json.RawMessage
	Type string
}

// queueSettings are the parts of a namespace subscription's properties that
// drive its queue.
type queueSettings struct {
	lock          time.Duration
	maxDelivery   int
	includedTypes []string
}

func parseQueueSettings(props json.RawMessage) queueSettings {
	var body struct {
		DeliveryConfiguration struct {
			Queue struct {
				ReceiveLockDurationInSeconds int `json:"receiveLockDurationInSeconds"`
				MaxDeliveryCount             int `json:"maxDeliveryCount"`
			} `json:"queue"`
		} `json:"deliveryConfiguration"`
		FiltersConfiguration struct {
			IncludedEventTypes []string `json:"includedEventTypes"`
		} `json:"filtersConfiguration"`
	}

	_ = json.Unmarshal(props, &body)

	q := body.DeliveryConfiguration.Queue
	s := queueSettings{
		lock:          time.Duration(q.ReceiveLockDurationInSeconds) * time.Second,
		maxDelivery:   q.MaxDeliveryCount,
		includedTypes: body.FiltersConfiguration.IncludedEventTypes,
	}

	if s.lock <= 0 {
		s.lock = defaultReceiveLockSeconds * time.Second
	}

	if s.maxDelivery <= 0 {
		s.maxDelivery = defaultMaxDeliveryCount
	}

	return s
}

func (s queueSettings) accepts(eventType string) bool {
	if len(s.includedTypes) == 0 {
		return true
	}

	for _, t := range s.includedTypes {
		if strings.EqualFold(t, eventType) {
			return true
		}
	}

	return false
}

// namespaceByNameLocked finds a namespace by its name alone, the way the data
// plane addresses it ({namespace}.{region}-1.eventgrid.azure.net).
func (s *namespaceStore) namespaceByNameLocked(name string) (*Namespace, bool) {
	for _, ns := range s.byID {
		if strings.EqualFold(ns.Name, name) {
			return ns, true
		}
	}

	return nil, false
}

// NamespaceKeysByName returns the keys of the namespace a data-plane host names.
func (m *Mock) NamespaceKeysByName(name string) (key1, key2 string, err error) {
	s := m.namespaces
	s.mu.RLock()
	ns, ok := s.namespaceByNameLocked(name)
	s.mu.RUnlock()

	if !ok {
		return "", "", errors.Newf(errors.NotFound, "namespace %q not found", name)
	}

	return m.NamespaceKeys(ns.Subscription, ns.ResourceGroup, ns.Name)
}

func (s *namespaceStore) dataTopicLocked(nsName, topic string) (*NamespaceTopic, error) {
	ns, ok := s.namespaceByNameLocked(nsName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace %q not found", nsName)
	}

	t, ok := ns.Topics[topic]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found in namespace %q", topic, nsName)
	}

	return t, nil
}

func (s *namespaceStore) dataSubscriptionLocked(nsName, topic, name string) (*NamespaceSubscription, error) {
	t, err := s.dataTopicLocked(nsName, topic)
	if err != nil {
		return nil, err
	}

	es, ok := t.Subscriptions[name]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event subscription %q not found on topic %q", name, topic)
	}

	return es, nil
}

// PublishToNamespaceTopic queues each event on every subscription of the topic
// whose filter accepts its type.
func (m *Mock) PublishToNamespaceTopic(nsName, topic string, events []PublishedCloudEvent) error {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	t, err := s.dataTopicLocked(nsName, topic)
	if err != nil {
		return err
	}

	for _, es := range t.Subscriptions {
		settings := parseQueueSettings(es.Properties)

		for _, e := range events {
			if settings.accepts(e.Type) {
				es.Queue = append(es.Queue, &QueuedEvent{Event: e.Raw, EventType: e.Type})
			}
		}
	}

	return nil
}

// ReceiveFromNamespaceSubscription locks and returns up to maxEvents available
// events. An event whose lock expired is available again; one received more
// than maxDeliveryCount times is dropped.
func (m *Mock) ReceiveFromNamespaceSubscription(nsName, topic, name string, maxEvents int) ([]ReceivedEvent, error) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	es, err := s.dataSubscriptionLocked(nsName, topic, name)
	if err != nil {
		return nil, err
	}

	settings := parseQueueSettings(es.Properties)
	now := m.opts.Clock.Now()
	kept := es.Queue[:0]

	var out []ReceivedEvent

	for _, q := range es.Queue {
		if len(out) < maxEvents && q.available(now) {
			if q.DeliveryCount >= settings.maxDelivery {
				continue
			}

			q.DeliveryCount++
			q.LockToken = idgen.UUID()
			q.LockedUntil = now.Add(settings.lock)
			out = append(out, ReceivedEvent{Event: q.Event, LockToken: q.LockToken, DeliveryCount: q.DeliveryCount})
		}

		kept = append(kept, q)
	}

	es.Queue = kept

	return out, nil
}

func (q *QueuedEvent) available(now time.Time) bool {
	if now.Before(q.AvailableAt) {
		return false
	}

	return q.LockToken == "" || now.After(q.LockedUntil)
}

// SettleNamespaceEvents applies a settle action to the events holding the given
// lock tokens: acknowledge and reject remove them, release makes them available
// again after delay, renewLock extends the lock. A token with no live lock is
// returned in failed.
func (m *Mock) SettleNamespaceEvents(nsName, topic, name, action string, tokens []string,
	delay time.Duration,
) (succeeded, failed []string, err error) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	es, err := s.dataSubscriptionLocked(nsName, topic, name)
	if err != nil {
		return nil, nil, err
	}

	settings := parseQueueSettings(es.Properties)
	now := m.opts.Clock.Now()

	for _, tok := range tokens {
		i := lockedIndex(es.Queue, tok, now)
		if i < 0 {
			failed = append(failed, tok)
			continue
		}

		succeeded = append(succeeded, tok)
		es.Queue = applySettle(es.Queue, i, action, now, delay, settings.lock)
	}

	return succeeded, failed, nil
}

func lockedIndex(queue []*QueuedEvent, token string, now time.Time) int {
	for i, q := range queue {
		if token != "" && q.LockToken == token && !now.After(q.LockedUntil) {
			return i
		}
	}

	return -1
}

func applySettle(queue []*QueuedEvent, i int, action string, now time.Time, delay, lock time.Duration) []*QueuedEvent {
	q := queue[i]

	switch action {
	case SettleRelease:
		q.LockToken, q.LockedUntil, q.AvailableAt = "", time.Time{}, now.Add(delay)
	case SettleRenewLock:
		q.LockedUntil = now.Add(lock)
	default:
		return append(queue[:i], queue[i+1:]...)
	}

	return queue
}
