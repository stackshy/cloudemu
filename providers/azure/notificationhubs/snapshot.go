package notificationhubs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// adoptedIDBytes is the length of the id of a namespace made on restore.
const adoptedIDBytes = 8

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
	// DefaultRules says the SAS rules include the default ones. A snapshot
	// without it was taken when they were only added on first use.
	DefaultRules bool `json:"defaultRules,omitempty"`
}

// topicSnapshot mirrors topicData, promoting its nested subscription store and
// its message log.
type topicSnapshot struct {
	Info          driver.TopicInfo   `json:"info"`
	Subscriptions json.RawMessage    `json:"subscriptions,omitempty"`
	Messages      []publishedMessage `json:"messages,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused:
// Notification Hubs holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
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

	return json.Marshal(snap)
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
	td.mu.RLock()
	defer td.mu.RUnlock()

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
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap nhSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("notificationhubs: parse snapshot: %w", err)
	}

	kept := keptNames(snap.Topics)
	topics := make(map[string]*topicData, len(kept))

	for key, name := range kept {
		td, err := restoreTopic(snap.Topics[name])
		if err != nil {
			return err
		}

		topics[key] = td
	}

	m.adoptHubs(topics)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.topics.Clear()

	for key, td := range topics {
		m.topics.Set(key, td)
	}

	if err := m.restoreAzureStores(&snap, kept); err != nil {
		return err
	}

	if !snap.DefaultRules {
		for _, td := range topics {
			m.seedDefaultRules(td.info.Name)
		}
	}

	return nil
}

// keptNames maps the key of every topic to restore to its name in the snapshot.
// Older versions told names apart by case. Of the hubs that now have the same
// name, one in the resource group of its namespace is kept; otherwise, and for
// namespaces, it is the name that sorts last.
func keptNames(topics map[string]*topicSnapshot) map[string]string {
	names := slices.Sorted(maps.Keys(topics))
	kept := make(map[string]string, len(names))

	for _, name := range names {
		if !strings.Contains(name, hubSep) {
			kept[topicKey(name)] = name
		}
	}

	for _, name := range names {
		key := topicKey(name)

		nsKey, _, isHub := strings.Cut(key, hubSep)
		if !isHub {
			continue
		}

		current, taken := kept[key]
		if namespace, ok := kept[nsKey]; ok && taken {
			home := topics[namespace].Info.Scope
			if inScope(topics[current].Info.Scope, home) && !inScope(topics[name].Info.Scope, home) {
				continue
			}
		}

		kept[key] = name
	}

	return kept
}

// adoptHubs puts every hub under a namespace of its own scope. Older versions
// accepted a hub whose namespace did not exist or was in another resource group,
// and such a hub could be listed but not read or deleted.
func (m *Mock) adoptHubs(topics map[string]*topicData) {
	for _, key := range slices.Sorted(maps.Keys(topics)) {
		nsKey, _, isHub := strings.Cut(key, hubSep)
		if !isHub {
			continue
		}

		hub := &topics[key].info

		ns, ok := topics[nsKey]
		if !ok {
			ns = m.namespaceOf(hub)
			topics[nsKey] = ns
		}

		if !inScope(hub.Scope, ns.info.Scope) {
			hub.Scope = ns.info.Scope
			hub.ResourceID = m.resourceID(&driver.TopicConfig{Name: hub.Name, Scope: hub.Scope})
		}
	}
}

// namespaceOf builds the namespace a stored hub lacks, in the hub's scope. Its
// id follows from the name, so restoring a snapshot again gives the same state.
func (m *Mock) namespaceOf(hub *driver.TopicInfo) *topicData {
	name, _, _ := strings.Cut(hub.Name, hubSep)
	sum := sha256.Sum256([]byte(topicKey(name)))

	return &topicData{
		info: driver.TopicInfo{
			ID:         "topic-" + hex.EncodeToString(sum[:adoptedIDBytes]),
			Name:       name,
			Scope:      hub.Scope,
			ResourceID: m.resourceID(&driver.TopicConfig{Name: name, Scope: hub.Scope}),
			Tags:       map[string]string{},
			Region:     hub.Region,
		},
		subscriptions: memstore.New[driver.SubscriptionInfo](),
	}
}

// restoreAzureStores loads what belongs to the topics. An older snapshot can
// also hold entries of deleted hubs and of names that are not kept; those must
// not reach the hub that has the name now, so only exact names are loaded.
func (m *Mock) restoreAzureStores(snap *nhSnapshot, kept map[string]string) error {
	wanted := func(resource string) bool {
		return snap.DefaultRules || kept[topicKey(resource)] == resource
	}

	return errors.Join(
		loadStore(m.nsMeta, snap.NSMeta, wanted),
		loadStore(m.sasRules, snap.SASRules, wanted),
		loadStore(m.registrations, snap.Registrations, wanted),
		loadStore(m.pnsCreds, snap.PNSCreds, wanted),
	)
}

// loadStore replaces a store's content with the entries of wanted resources.
// Older snapshots kept the resource part of a key in the caller's casing, so it
// is normalized here.
func loadStore[V any](s *memstore.Store[V], data json.RawMessage, wanted func(resource string) bool) error {
	var entries map[string]V

	if len(data) > 0 {
		if err := json.Unmarshal(data, &entries); err != nil {
			return fmt.Errorf("notificationhubs: restore store: %w", err)
		}
	}

	s.Clear()

	for k, v := range entries {
		resource, rest, composite := strings.Cut(k, sasCompositeSep)
		if !wanted(resource) {
			continue
		}

		key := topicKey(resource)
		if composite {
			key += sasCompositeSep + rest
		}

		s.Set(key, v)
	}

	return nil
}

func restoreTopic(ts *topicSnapshot) (*topicData, error) {
	td := &topicData{
		info:          ts.Info,
		subscriptions: memstore.New[driver.SubscriptionInfo](),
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
