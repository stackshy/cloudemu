package notificationhubs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// nhSnapshot is the full serialized state of the Notification Hubs mock: every
// topic (hub) keyed by name, plus the Azure-only namespace metadata, SAS rules,
// registrations, and PNS credentials stores. topicData holds a nested
// subscriptions store (fully-exported driver.SubscriptionInfo) and a message log,
// both promoted; the four Azure stores hold exported driver value types and
// round-trip through the generic memstore helper. The mutexes, the monitoring
// backend, and *config.Options are intentionally not captured.
type nhSnapshot struct {
	Topics        map[string]*topicSnapshot `json:"topics,omitempty"`
	NSMeta        json.RawMessage           `json:"nsMeta,omitempty"`
	SASRules      json.RawMessage           `json:"sasRules,omitempty"`
	Registrations json.RawMessage           `json:"registrations,omitempty"`
	PNSCreds      json.RawMessage           `json:"pnsCreds,omitempty"`
	// DefaultRules is always true: the SAS rules include the default ones.
	DefaultRules bool `json:"defaultRules,omitempty"`
}

// topicSnapshot mirrors topicData, promoting its nested subscription store and
// its message log.
type topicSnapshot struct {
	Info          driver.TopicInfo   `json:"info"`
	Subscriptions json.RawMessage    `json:"subscriptions,omitempty"`
	Messages      []publishedMessage `json:"messages,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Notification Hubs holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := nhSnapshot{Topics: make(map[string]*topicSnapshot, m.topics.Len()), DefaultRules: true}

	for name, td := range m.topics.All() {
		ts, err := snapshotTopic(td)
		if err != nil {
			return nil, err
		}

		snap.Topics[name] = ts
	}

	if len(snap.Topics) == 0 {
		snap.Topics = nil
	}

	if err := m.snapshotAzureStores(&snap); err != nil {
		return nil, err
	}

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotAzureStores(snap *nhSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.NSMeta, m.nsMeta.Snapshot},
		{&snap.SASRules, m.sasRules.Snapshot},
		{&snap.Registrations, m.registrations.Snapshot},
		{&snap.PNSCreds, m.pnsCreds.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("notificationhubs: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

func snapshotTopic(td *topicData) (*topicSnapshot, error) {
	subs, err := td.subscriptions.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("notificationhubs: snapshot subscriptions: %w", err)
	}

	ts := &topicSnapshot{Info: td.info, Subscriptions: subs}

	if len(td.messages) > 0 {
		ts.Messages = make([]publishedMessage, len(td.messages))
		copy(ts.Messages, td.messages)
	}

	return ts, nil
}

// Restore replaces the mock's state with the snapshot. State the snapshot does
// not have is cleared.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap nhSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("notificationhubs: parse snapshot: %w", err)
	}

	topics := make(map[string]*topicData, len(snap.Topics))

	for key, ts := range snap.Topics {
		td, err := restoreTopic(ts, memstore.WithCounter(m.writes))
		if err != nil {
			return err
		}

		topics[key] = td
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.topics.Clear()

	for key, td := range topics {
		m.topics.Set(key, td)
	}

	err := errors.Join(
		loadStore(m.nsMeta, snap.NSMeta),
		loadStore(m.sasRules, snap.SASRules),
		loadStore(m.registrations, snap.Registrations),
		loadStore(m.pnsCreds, snap.PNSCreds),
	)

	// Older states can hold registrations without a platform.
	for _, key := range m.registrations.Keys() {
		m.registrations.Update(key, func(reg driver.AzureRegistration) driver.AzureRegistration {
			reg.Platform = cmp.Or(reg.Platform, defaultPlatform)

			return reg
		})
	}

	return err
}

// loadStore replaces a store's content with the snapshot's.
func loadStore[V any](s *memstore.Store[V], data json.RawMessage) error {
	s.Clear()

	if len(data) == 0 {
		return nil
	}

	if err := s.LoadSnapshot(data); err != nil {
		return fmt.Errorf("notificationhubs: restore store: %w", err)
	}

	return nil
}

func restoreTopic(ts *topicSnapshot, counted memstore.Option) (*topicData, error) {
	td := &topicData{
		info:          ts.Info,
		subscriptions: memstore.New[driver.SubscriptionInfo](counted),
	}

	if len(ts.Subscriptions) > 0 {
		if err := td.subscriptions.LoadSnapshot(ts.Subscriptions); err != nil {
			return nil, fmt.Errorf("notificationhubs: restore subscriptions: %w", err)
		}
	}

	if len(ts.Messages) > 0 {
		td.messages = make([]publishedMessage, len(ts.Messages))
		copy(td.messages, ts.Messages)
	}

	return td, nil
}
