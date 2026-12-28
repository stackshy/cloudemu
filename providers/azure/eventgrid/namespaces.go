package eventgrid

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/errors"
)

// Namespace is an Event Grid namespace (Microsoft.EventGrid/namespaces), the v2
// resource that holds namespace topics whose subscriptions are pull queues.
// Properties and Sku are the caller's ARM JSON, kept verbatim.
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

func namespaceKey(sub, rg, name string) string {
	return strings.ToLower(sub + "|" + rg + "|" + name)
}

// PutNamespace creates ns, or updates the namespace of that name in place while
// keeping its topics and key generations. It reports whether it was created.
func (m *Mock) PutNamespace(ns *Namespace) (*Namespace, bool) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	key := namespaceKey(ns.Subscription, ns.ResourceGroup, ns.Name)

	cur, ok := s.byID[key]
	if !ok {
		cur = &Namespace{Topics: map[string]*NamespaceTopic{}}
		s.byID[key] = cur
	}

	topics, g1, g2 := cur.Topics, cur.Key1Gen, cur.Key2Gen
	*cur = *ns
	cur.Topics, cur.Key1Gen, cur.Key2Gen = topics, g1, g2

	return cloneNamespace(cur), !ok
}

// GetNamespace returns the namespace, or NotFound.
func (m *Mock) GetNamespace(sub, rg, name string) (*Namespace, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.byID[namespaceKey(sub, rg, name)]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace %q not found", name)
	}

	return cloneNamespace(ns), nil
}

// DeleteNamespace removes the namespace with its topics. It reports whether the
// namespace existed.
func (m *Mock) DeleteNamespace(ctx context.Context, sub, rg, name string) bool {
	defer m.Extensions().Deleted(ctx, nil, sub, rg, "Microsoft.EventGrid/namespaces", name)

	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	key := namespaceKey(sub, rg, name)
	_, ok := s.byID[key]
	delete(s.byID, key)

	return ok
}

// ListNamespaces returns the namespaces of a subscription, or of one of its
// resource groups when rg is set, sorted by name.
func (m *Mock) ListNamespaces(sub, rg string) []*Namespace {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*Namespace, 0, len(s.byID))

	for _, ns := range s.byID {
		if strings.EqualFold(ns.Subscription, sub) && (rg == "" || strings.EqualFold(ns.ResourceGroup, rg)) {
			out = append(out, cloneNamespace(ns))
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
func (m *Mock) NamespaceKeys(sub, rg, name string) (key1, key2 string, err error) {
	ns, err := m.GetNamespace(sub, rg, name)
	if err != nil {
		return "", "", err
	}

	return namespaceKeyValue(ns, nsKey1, ns.Key1Gen), namespaceKeyValue(ns, nsKey2, ns.Key2Gen), nil
}

// Names of a namespace's two shared access keys.
const (
	nsKey1 = "key1"
	nsKey2 = "key2"
)

// RegenerateNamespaceKey rotates key1 or key2 and returns both keys.
func (m *Mock) RegenerateNamespaceKey(sub, rg, name, keyName string) (key1, key2 string, err error) {
	if keyName != nsKey1 && keyName != nsKey2 {
		return "", "", errors.New(errors.InvalidArgument, "keyName must be key1 or key2")
	}

	s := m.namespaces
	s.mu.Lock()

	ns, ok := s.byID[namespaceKey(sub, rg, name)]
	if ok && keyName == nsKey1 {
		ns.Key1Gen++
	} else if ok {
		ns.Key2Gen++
	}

	s.mu.Unlock()

	if !ok {
		return "", "", errors.Newf(errors.NotFound, "namespace %q not found", name)
	}

	return m.NamespaceKeys(sub, rg, name)
}

func namespaceKeyValue(ns *Namespace, which string, gen int) string {
	sum := sha256.Sum256([]byte("eventgrid-namespace\x00" + strings.ToLower(ns.Subscription+"/"+ns.ResourceGroup+"/"+ns.Name) +
		"\x00" + which + "\x00" + strconv.Itoa(gen)))

	return base64.StdEncoding.EncodeToString(sum[:])
}

// PutNamespaceTopic creates or updates a topic in a namespace. It reports
// whether the topic was created.
func (m *Mock) PutNamespaceTopic(sub, rg, nsName, topic string, props json.RawMessage) (*NamespaceTopic, bool, error) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.byID[namespaceKey(sub, rg, nsName)]
	if !ok {
		return nil, false, errors.Newf(errors.NotFound, "namespace %q not found", nsName)
	}

	t, exists := ns.Topics[topic]
	if !exists {
		t = &NamespaceTopic{Name: topic, Subscriptions: map[string]*NamespaceSubscription{}}
		ns.Topics[topic] = t
	}

	t.Properties = props

	return cloneTopic(t), !exists, nil
}

// GetNamespaceTopic returns a namespace topic, or NotFound.
func (m *Mock) GetNamespaceTopic(sub, rg, nsName, topic string) (*NamespaceTopic, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, err := s.topicLocked(sub, rg, nsName, topic)
	if err != nil {
		return nil, err
	}

	return cloneTopic(t), nil
}

// DeleteNamespaceTopic removes a topic with its subscriptions and queued events.
func (m *Mock) DeleteNamespaceTopic(ctx context.Context, sub, rg, nsName, topic string) bool {
	defer m.Extensions().Deleted(ctx, nil, sub, rg, "Microsoft.EventGrid/namespaces/topics", nsName, topic)

	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.byID[namespaceKey(sub, rg, nsName)]
	if !ok {
		return false
	}

	_, ok = ns.Topics[topic]
	delete(ns.Topics, topic)

	return ok
}

// ListNamespaceTopics returns a namespace's topics sorted by name.
func (m *Mock) ListNamespaceTopics(sub, rg, nsName string) ([]*NamespaceTopic, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.byID[namespaceKey(sub, rg, nsName)]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace %q not found", nsName)
	}

	out := make([]*NamespaceTopic, 0, len(ns.Topics))
	for _, t := range ns.Topics {
		out = append(out, cloneTopic(t))
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

func (s *namespaceStore) topicLocked(sub, rg, nsName, topic string) (*NamespaceTopic, error) {
	ns, ok := s.byID[namespaceKey(sub, rg, nsName)]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace %q not found", nsName)
	}

	t, ok := ns.Topics[topic]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "namespace topic %q not found", topic)
	}

	return t, nil
}

// PutNamespaceSubscription creates or updates a namespace topic event
// subscription, keeping its queue. It reports whether it was created.
func (m *Mock) PutNamespaceSubscription(sub, rg, nsName, topic, name string, props json.RawMessage) (*NamespaceSubscription, bool, error) {
	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	t, err := s.topicLocked(sub, rg, nsName, topic)
	if err != nil {
		return nil, false, err
	}

	es, exists := t.Subscriptions[name]
	if !exists {
		es = &NamespaceSubscription{Name: name}
		t.Subscriptions[name] = es
	}

	es.Properties = props

	return cloneSubscription(es), !exists, nil
}

// GetNamespaceSubscription returns a namespace topic event subscription.
func (m *Mock) GetNamespaceSubscription(sub, rg, nsName, topic, name string) (*NamespaceSubscription, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, err := s.topicLocked(sub, rg, nsName, topic)
	if err != nil {
		return nil, err
	}

	es, ok := t.Subscriptions[name]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "event subscription %q not found", name)
	}

	return cloneSubscription(es), nil
}

// DeleteNamespaceSubscription removes a namespace topic event subscription.
func (m *Mock) DeleteNamespaceSubscription(ctx context.Context, sub, rg, nsName, topic, name string) bool {
	defer m.Extensions().Deleted(ctx, nil, sub, rg, "Microsoft.EventGrid/namespaces/topics/eventSubscriptions",
		nsName, topic, name)

	s := m.namespaces
	s.mu.Lock()
	defer s.mu.Unlock()

	t, err := s.topicLocked(sub, rg, nsName, topic)
	if err != nil {
		return false
	}

	_, ok := t.Subscriptions[name]
	delete(t.Subscriptions, name)

	return ok
}

// ListNamespaceSubscriptions returns a namespace topic's subscriptions sorted
// by name.
func (m *Mock) ListNamespaceSubscriptions(sub, rg, nsName, topic string) ([]*NamespaceSubscription, error) {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, err := s.topicLocked(sub, rg, nsName, topic)
	if err != nil {
		return nil, err
	}

	out := make([]*NamespaceSubscription, 0, len(t.Subscriptions))
	for _, es := range t.Subscriptions {
		out = append(out, cloneSubscription(es))
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

func cloneNamespace(ns *Namespace) *Namespace {
	out := *ns
	out.Topics = nil

	return &out
}

func cloneTopic(t *NamespaceTopic) *NamespaceTopic {
	return &NamespaceTopic{Name: t.Name, Properties: t.Properties}
}

func cloneSubscription(es *NamespaceSubscription) *NamespaceSubscription {
	return &NamespaceSubscription{Name: es.Name, Properties: es.Properties}
}
