package eventgrid

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	// defaultReceiveLockSeconds and defaultMaxDeliveryCount are the queue
	// settings a namespace subscription gets when the caller leaves them out.
	defaultReceiveLockSeconds = 60
	defaultMaxDeliveryCount   = 10

	// maxReceiveEvents is the most events one receive call may ask for.
	maxReceiveEvents = 100

	reasonBadRequest = "BadRequest"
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
func (m *Mock) NamespaceKeysByName(_ context.Context, name string) (*driver.EventGridKeys, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.namespaceByNameLocked(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace %q not found", name)
	}

	return ns.keys(), nil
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
func (m *Mock) PublishToNamespaceTopic(_ context.Context, nsName, topic string, events []driver.EventGridPublishedEvent) error {
	size := 0
	for i := range events {
		size += len(events[i].Raw)
	}

	// Several events travel as one JSON array: its brackets and commas count too.
	if n := len(events); n > 1 {
		size += n + 1
	}

	if err := m.CheckBatchSize(size); err != nil {
		return err
	}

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
func (m *Mock) ReceiveFromNamespaceSubscription(_ context.Context, nsName, topic, name string,
	maxEvents int) ([]driver.EventGridReceivedEvent, error) {
	if maxEvents < 1 || maxEvents > maxReceiveEvents {
		return nil, errors.NewReason(errors.InvalidArgument, reasonBadRequest, "maxEvents must be between 1 and 100.")
	}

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

	var out []driver.EventGridReceivedEvent

	for _, q := range es.Queue {
		if len(out) < maxEvents && q.available(now) {
			if q.DeliveryCount >= settings.maxDelivery {
				continue
			}

			q.DeliveryCount++
			q.LockToken = idgen.UUID()
			q.LockedUntil = now.Add(settings.lock)
			out = append(out, driver.EventGridReceivedEvent{Event: q.Event, LockToken: q.LockToken, DeliveryCount: q.DeliveryCount})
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
func (m *Mock) SettleNamespaceEvents(_ context.Context, nsName, topic, name, action string, tokens []string,
	delay time.Duration,
) (succeeded, failed []string, err error) {
	if len(tokens) == 0 {
		return nil, nil, errors.NewReason(errors.InvalidArgument, reasonBadRequest, "lockTokens must contain at least one token.")
	}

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
	case driver.EventGridSettleRelease:
		q.LockToken, q.LockedUntil, q.AvailableAt = "", time.Time{}, now.Add(delay)
	case driver.EventGridSettleRenewLock:
		q.LockedUntil = now.Add(lock)
	default:
		return append(queue[:i], queue[i+1:]...)
	}

	return queue
}
