package servicebus

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.AzureEntityResolver = (*Mock)(nil)

// HasNamespace reports whether a namespace of that name exists in any scope.
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) HasNamespace(name string) bool { return m.namespaces.Has(namespaceKey(name)) }

// ResolveNamespace returns the ARM reference of the namespace named name.
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) ResolveNamespace(name string) (driver.AzureNamespaceRef, error) {
	ns, ok := m.namespaces.Get(namespaceKey(name))
	if !ok {
		return driver.AzureNamespaceRef{}, cerrors.New(cerrors.NotFound, "The specified service namespace could not be found.")
	}

	return driver.AzureNamespaceRef{
		Subscription:  ns.Subscription,
		ResourceGroup: ns.ResourceGroup,
		Name:          ns.Name,
	}, nil
}

// searchNamespaces returns the namespace of that name, or all of them by name
// when it is empty, so a bare entity name still resolves.
func (m *Mock) searchNamespaces(name string) []*namespaceState {
	if name == "" {
		return m.namespaces.SortedValues()
	}

	if ns, ok := m.namespaces.Get(namespaceKey(name)); ok {
		return []*namespaceState{ns}
	}

	return nil
}

// findTopic returns the stored topic a data-plane address names. It is shared
// and read-only.
func (m *Mock) findTopic(namespace, topic string) (*topicRecord, bool) {
	for _, ns := range m.searchNamespaces(namespace) {
		if t, ok := ns.Topics[entityKey(ns.Topics, topic)]; ok {
			return t, true
		}
	}

	return nil, false
}

// ResolveQueue finds the queue a data-plane address names.
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) ResolveQueue(namespace, queue string) (driver.AzureEntityEndpoint, bool) {
	for _, ns := range m.searchNamespaces(namespace) {
		if q, ok := ns.Queues[entityKey(ns.Queues, queue)]; ok {
			return driver.AzureEntityEndpoint{
				URL:              q.URL,
				DeadLetterURL:    q.DeadLetterURL,
				LockSeconds:      lockDurationSeconds(q.Settings.LockDuration),
				TTLSeconds:       ttlSecondsFromISO(q.Settings.DefaultMessageTimeToLive),
				MaxMessageSizeKB: q.Settings.MaxMessageSizeInKilobytes,
			}, true
		}
	}

	return driver.AzureEntityEndpoint{}, false
}

// ResolveTopic finds the topic a data-plane address names and returns its
// maximum message size.
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) ResolveTopic(namespace, topic string) (maxMessageSizeKB int64, ok bool) {
	t, ok := m.findTopic(namespace, topic)
	if !ok {
		return 0, false
	}

	return t.Settings.MaxMessageSizeInKilobytes, true
}

// ResolveSubscription finds the subscription a data-plane address names.
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) ResolveSubscription(namespace, topic, subscription string) (driver.AzureEntityEndpoint, bool) {
	t, ok := m.findTopic(namespace, topic)
	if !ok {
		return driver.AzureEntityEndpoint{}, false
	}

	s, ok := t.Subs[entityKey(t.Subs, subscription)]
	if !ok {
		return driver.AzureEntityEndpoint{}, false
	}

	return driver.AzureEntityEndpoint{
		URL:              s.URL,
		DeadLetterURL:    s.DeadLetterURL,
		LockSeconds:      lockDurationSeconds(s.Settings.LockDuration),
		TTLSeconds:       ttlSecondsFromISO(s.Settings.DefaultMessageTimeToLive),
		MaxMessageSizeKB: t.Settings.MaxMessageSizeInKilobytes,
	}, true
}

// ResolveSessionEntity finds the queue or subscription a session address names.
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) ResolveSessionEntity(namespace, entity, subscription string) (driver.AzureEntityEndpoint, error) {
	ep, ok := m.ResolveQueue(namespace, entity)
	if subscription != "" {
		ep, ok = m.ResolveSubscription(namespace, entity, subscription)
	}

	if !ok {
		return driver.AzureEntityEndpoint{}, cerrors.New(cerrors.NotFound, "entity not found: "+entity)
	}

	return ep, nil
}

// CheckTopicReceive refuses a receive from a topic: its messages are in its
// subscriptions.
//
//cloudemu:nointercept a routing rule of the data plane; no Azure operation
func (*Mock) CheckTopicReceive() error {
	return cerrors.NewReason(cerrors.FailedPrecondition, "InvalidOperation",
		"cannot receive directly from a topic; address a topic subscription")
}
