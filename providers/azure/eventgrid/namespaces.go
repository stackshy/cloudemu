package eventgrid

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// Namespace is the stored record of an Event Grid namespace
// (Microsoft.EventGrid/namespaces), the v2 resource that holds namespace topics
// whose subscriptions are pull queues.
// Properties and Sku are the caller's ARM JSON as sent; reads add the defaults.
type Namespace struct {
	Subscription  string
	ResourceGroup string
	Name          string
	Location      string
	Tags          map[string]string
	Sku           json.RawMessage
	Identity      json.RawMessage
	Properties    json.RawMessage
	Key1Gen       int
	Key2Gen       int
	Topics        map[string]*NamespaceTopic
}

// NamespaceTopic is a topic in a namespace.
type NamespaceTopic struct {
	Name          string
	Properties    json.RawMessage
	Subscriptions map[string]*NamespaceSubscription
}

// NamespaceSubscription is a namespace topic event subscription. Queue holds
// the events waiting to be received, in publish order.
type NamespaceSubscription struct {
	Name       string
	Properties json.RawMessage
	Queue      []*QueuedEvent
}

// namespaceStore keeps the namespaces, keyed by subscription, resource group
// and name.
type namespaceStore struct {
	mu   sync.RWMutex
	byID map[string]*Namespace
}

func newNamespaceStore() *namespaceStore {
	return &namespaceStore{byID: map[string]*Namespace{}}
}

func namespaceKey(ref driver.EventGridRef) string {
	return strings.ToLower(ref.Subscription + "|" + ref.ResourceGroup + "|" + ref.Name)
}

func (s *namespaceStore) namespaceLocked(ref driver.EventGridRef) (*Namespace, error) {
	ns, ok := s.byID[namespaceKey(ref)]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace %q not found", ref.Name)
	}

	return ns, nil
}

// PutNamespace creates the namespace, or updates it in place while keeping its
// topics and key generations. It reports whether it was created.
//
//nolint:gocritic // hugeParam: the driver passes inputs by value
func (m *Mock) PutNamespace(_ context.Context, ref driver.EventGridRef,
	in driver.EventGridNamespaceInput) (*driver.EventGridNamespace, bool, error) {
	if in.Location == "" {
		return nil, false, errors.NewReason(errors.InvalidArgument, "LocationRequired",
			"The location property is required for this definition.")
	}

	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	key := namespaceKey(ref)

	cur, ok := s.byID[key]
	if !ok {
		cur = &Namespace{Topics: map[string]*NamespaceTopic{}}
		s.byID[key] = cur
	}

	cur.Subscription, cur.ResourceGroup, cur.Name = ref.Subscription, ref.ResourceGroup, ref.Name
	cur.Location, cur.Tags = in.Location, maps.Clone(in.Tags)
	cur.Sku, cur.Identity, cur.Properties = slices.Clone(in.Sku), slices.Clone(in.Identity), slices.Clone(in.Properties)

	return cur.view(), !ok, nil
}

// GetNamespace returns the namespace, or NotFound.
func (m *Mock) GetNamespace(_ context.Context, ref driver.EventGridRef) (*driver.EventGridNamespace, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, err := s.namespaceLocked(ref)
	if err != nil {
		return nil, err
	}

	return ns.view(), nil
}

// DeleteNamespace removes the namespace with its topics. It reports whether the
// namespace existed.
func (m *Mock) DeleteNamespace(ctx context.Context, ref driver.EventGridRef) (bool, error) {
	defer m.Extensions().Deleted(ctx, nil, ref.Subscription, ref.ResourceGroup, "Microsoft.EventGrid/namespaces", ref.Name)

	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	key := namespaceKey(ref)
	_, ok := s.byID[key]
	delete(s.byID, key)

	return ok, nil
}

// ListNamespaces returns the namespaces of a subscription, or of one of its
// resource groups when rg is set, sorted by name.
func (m *Mock) ListNamespaces(_ context.Context, sub, rg string) ([]driver.EventGridNamespace, error) {
	return m.namespacesIn(sub, rg), nil
}

func (m *Mock) namespacesIn(sub, rg string) []driver.EventGridNamespace {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]driver.EventGridNamespace, 0, len(s.byID))

	for _, ns := range s.byID {
		if strings.EqualFold(ns.Subscription, sub) && (rg == "" || strings.EqualFold(ns.ResourceGroup, rg)) {
			out = append(out, *ns.view())
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// purgeNamespaces drops the namespaces in a resource group.
func (m *Mock) purgeNamespaces(sub, rg string) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	for k, ns := range s.byID {
		if strings.EqualFold(ns.Subscription, sub) && strings.EqualFold(ns.ResourceGroup, rg) {
			delete(s.byID, k)
		}
	}
}

// NamespaceKeys returns the namespace's two shared access keys.
func (m *Mock) NamespaceKeys(_ context.Context, ref driver.EventGridRef) (*driver.EventGridKeys, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, err := s.namespaceLocked(ref)
	if err != nil {
		return nil, err
	}

	return ns.keys(), nil
}

// RegenerateNamespaceKey rotates key1 or key2 and returns both keys.
func (m *Mock) RegenerateNamespaceKey(_ context.Context, ref driver.EventGridRef, keyName string) (*driver.EventGridKeys, error) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, err := s.namespaceLocked(ref)
	if err != nil {
		return nil, err
	}

	switch keyName {
	case driver.EventGridKey1:
		ns.Key1Gen++
	case driver.EventGridKey2:
		ns.Key2Gen++
	default:
		return nil, errors.New(errors.InvalidArgument, "keyName must be key1 or key2")
	}

	return ns.keys(), nil
}

// keys returns the shared access keys of ns. The caller holds the store lock.
func (ns *Namespace) keys() *driver.EventGridKeys {
	return &driver.EventGridKeys{
		Key1: namespaceKeyValue(ns, driver.EventGridKey1, ns.Key1Gen),
		Key2: namespaceKeyValue(ns, driver.EventGridKey2, ns.Key2Gen),
	}
}

func namespaceKeyValue(ns *Namespace, which string, gen int) string {
	sum := sha256.Sum256([]byte("eventgrid-namespace\x00" + strings.ToLower(ns.Subscription+"/"+ns.ResourceGroup+"/"+ns.Name) +
		"\x00" + which + "\x00" + strconv.Itoa(gen)))

	return base64.StdEncoding.EncodeToString(sum[:])
}

// PutNamespaceTopic creates or updates a topic in a namespace. It reports
// whether the topic was created.
func (m *Mock) PutNamespaceTopic(_ context.Context, ref driver.EventGridRef, topic string,
	props json.RawMessage) (*driver.EventGridNamespaceChild, bool, error) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, err := s.namespaceLocked(ref)
	if err != nil {
		return nil, false, err
	}

	t, exists := ns.Topics[topic]
	if !exists {
		t = &NamespaceTopic{Name: topic, Subscriptions: map[string]*NamespaceSubscription{}}
		ns.Topics[topic] = t
	}

	t.Properties = slices.Clone(props)

	return topicView(t), !exists, nil
}

// GetNamespaceTopic returns a namespace topic, or NotFound.
func (m *Mock) GetNamespaceTopic(_ context.Context, ref driver.EventGridRef, topic string) (*driver.EventGridNamespaceChild, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, err := s.topicLocked(ref, topic)
	if err != nil {
		return nil, err
	}

	return topicView(t), nil
}

// DeleteNamespaceTopic removes a topic with its subscriptions and queued events.
func (m *Mock) DeleteNamespaceTopic(ctx context.Context, ref driver.EventGridRef, topic string) (bool, error) {
	defer m.Extensions().Deleted(ctx, nil, ref.Subscription, ref.ResourceGroup, "Microsoft.EventGrid/namespaces/topics", ref.Name, topic)

	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.byID[namespaceKey(ref)]
	if !ok {
		return false, nil
	}

	_, ok = ns.Topics[topic]
	delete(ns.Topics, topic)

	return ok, nil
}

// ListNamespaceTopics returns a namespace's topics sorted by name.
func (m *Mock) ListNamespaceTopics(_ context.Context, ref driver.EventGridRef) ([]driver.EventGridNamespaceChild, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, err := s.namespaceLocked(ref)
	if err != nil {
		return nil, err
	}

	out := make([]driver.EventGridNamespaceChild, 0, len(ns.Topics))
	for _, name := range slices.Sorted(maps.Keys(ns.Topics)) {
		out = append(out, *topicView(ns.Topics[name]))
	}

	return out, nil
}

func (s *namespaceStore) topicLocked(ref driver.EventGridRef, topic string) (*NamespaceTopic, error) {
	ns, err := s.namespaceLocked(ref)
	if err != nil {
		return nil, err
	}

	t, ok := ns.Topics[topic]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace topic %q not found", topic)
	}

	return t, nil
}

// PutNamespaceSubscription creates or updates a namespace topic event
// subscription, keeping its queue. It reports whether it was created.
func (m *Mock) PutNamespaceSubscription(_ context.Context, ref driver.EventGridRef, topic, name string,
	props json.RawMessage) (*driver.EventGridNamespaceChild, bool, error) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	t, err := s.topicLocked(ref, topic)
	if err != nil {
		return nil, false, err
	}

	es, exists := t.Subscriptions[name]
	if !exists {
		es = &NamespaceSubscription{Name: name}
		t.Subscriptions[name] = es
	}

	es.Properties = slices.Clone(props)

	return subscriptionView(es), !exists, nil
}

// GetNamespaceSubscription returns a namespace topic event subscription.
func (m *Mock) GetNamespaceSubscription(_ context.Context, ref driver.EventGridRef,
	topic, name string) (*driver.EventGridNamespaceChild, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, err := s.topicLocked(ref, topic)
	if err != nil {
		return nil, err
	}

	es, ok := t.Subscriptions[name]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event subscription %q not found", name)
	}

	return subscriptionView(es), nil
}

// DeleteNamespaceSubscription removes a namespace topic event subscription.
func (m *Mock) DeleteNamespaceSubscription(ctx context.Context, ref driver.EventGridRef, topic, name string) (bool, error) {
	defer m.Extensions().Deleted(ctx, nil, ref.Subscription, ref.ResourceGroup, "Microsoft.EventGrid/namespaces/topics/eventSubscriptions",
		ref.Name, topic, name)

	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.byID[namespaceKey(ref)]
	if !ok {
		return false, nil
	}

	t, ok := ns.Topics[topic]
	if !ok {
		return false, nil
	}

	_, ok = t.Subscriptions[name]
	delete(t.Subscriptions, name)

	return ok, nil
}

// ListNamespaceSubscriptions returns a namespace topic's subscriptions sorted
// by name.
func (m *Mock) ListNamespaceSubscriptions(_ context.Context, ref driver.EventGridRef,
	topic string) ([]driver.EventGridNamespaceChild, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, err := s.topicLocked(ref, topic)
	if err != nil {
		return nil, err
	}

	out := make([]driver.EventGridNamespaceChild, 0, len(t.Subscriptions))
	for _, name := range slices.Sorted(maps.Keys(t.Subscriptions)) {
		out = append(out, *subscriptionView(t.Subscriptions[name]))
	}

	return out, nil
}

// view returns a copy of ns as the driver shows it.
func (ns *Namespace) view() *driver.EventGridNamespace {
	sku := slices.Clone(ns.Sku)
	if len(sku) == 0 {
		sku = json.RawMessage(defaultNamespaceSku)
	}

	return &driver.EventGridNamespace{
		Subscription: ns.Subscription, ResourceGroup: ns.ResourceGroup, Name: ns.Name,
		EventGridNamespaceInput: driver.EventGridNamespaceInput{
			Location: ns.Location, Tags: maps.Clone(ns.Tags),
			Sku: sku, Identity: slices.Clone(ns.Identity), Properties: withDefaults(ns.Properties, namespaceDefaults),
		},
	}
}

func topicView(t *NamespaceTopic) *driver.EventGridNamespaceChild {
	return &driver.EventGridNamespaceChild{Name: t.Name, Properties: withDefaults(t.Properties, namespaceTopicDefaults)}
}

func subscriptionView(es *NamespaceSubscription) *driver.EventGridNamespaceChild {
	return &driver.EventGridNamespaceChild{Name: es.Name, Properties: withDefaults(es.Properties, namespaceSubscriptionDefaults)}
}

// defaultNamespaceSku is the sku of a namespace created without one.
const defaultNamespaceSku = `{"name":"Standard","capacity":1}`

// The views of a namespace, its topics and subscriptions fill what the caller
// left out. That is on read, so resources from older saved states get it too.

func setDefault(m map[string]any, key string, value any) {
	if _, ok := m[key]; !ok {
		m[key] = value
	}
}

func child(m map[string]any, key string) map[string]any {
	c, _ := m[key].(map[string]any)
	if c == nil {
		c = map[string]any{}
	}

	m[key] = c

	return c
}

func withDefaults(raw json.RawMessage, fill func(props map[string]any)) json.RawMessage {
	props := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &props)
	}

	fill(props)

	out, _ := json.Marshal(props)

	return out
}

func namespaceDefaults(props map[string]any) {
	setDefault(props, "publicNetworkAccess", defaultPublicNetworkAccess)
	setDefault(props, "minimumTlsVersionAllowed", "1.2")
	setDefault(props, "isZoneRedundant", false)
}

func namespaceTopicDefaults(props map[string]any) {
	setDefault(props, "publisherType", "Custom")
	setDefault(props, "inputSchema", cloudEventSchema)
	setDefault(props, "eventRetentionInDays", 1)
}

func namespaceSubscriptionDefaults(props map[string]any) {
	setDefault(props, "eventDeliverySchema", cloudEventSchema)

	dc := child(props, "deliveryConfiguration")
	setDefault(dc, "deliveryMode", "Queue")

	if dc["deliveryMode"] != "Queue" {
		return
	}

	q := child(dc, "queue")
	setDefault(q, "receiveLockDurationInSeconds", defaultReceiveLockSeconds)
	setDefault(q, "maxDeliveryCount", defaultMaxDeliveryCount)
	setDefault(q, "eventTimeToLive", "P1D")
}
