package servicebus

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// entityKey returns the key under which m stores the entity called name, or
// name itself when m holds no such entity. Azure compares the names of queues,
// topics, subscriptions and rules without case, so a name finds the entity
// whatever its casing, and the entity keeps the casing it was created with.
//
// An exact match wins. State saved before names were compared this way can
// hold two keys that differ only in case; each of them is still found by its
// own name, and any other casing finds the smallest of them.
func entityKey[V any](m map[string]V, name string) string {
	if _, ok := m[name]; ok {
		return name
	}

	key := name

	for k := range m {
		if strings.EqualFold(k, name) && (key == name || k < key) {
			key = k
		}
	}

	return key
}

// hasKeyFold reports whether m holds an entity called name, in any casing.
func hasKeyFold[V any](m map[string]V, name string) bool {
	_, ok := m[entityKey(m, name)]

	return ok
}

// storedNames returns the names of a topic and of one of its subscriptions as
// they were created, so that the ids of their children use them too. A name
// that is not found comes back as given.
func (m *Mock) storedNames(ns driver.AzureNamespaceRef, topic, sub string) (storedTopic, storedSub string) {
	st, err := m.getNamespace(ns)
	if err != nil {
		return topic, sub
	}

	topic = entityKey(st.Topics, topic)
	if t, ok := st.Topics[topic]; ok && sub != "" {
		sub = entityKey(t.Subs, sub)
	}

	return topic, sub
}

// scopeNames returns the queue and topic names of an authorization rule scope
// as they were created.
func (ns *namespaceState) scopeNames(scope *driver.AzureAuthorizationScope) (queue, topic string) {
	queue, topic = scope.Queue, scope.Topic

	if queue != "" {
		queue = entityKey(ns.Queues, queue)
	}

	if topic != "" {
		topic = entityKey(ns.Topics, topic)
	}

	return queue, topic
}
