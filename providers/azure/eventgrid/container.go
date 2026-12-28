package eventgrid

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a topic, domain, system topic or namespace in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(
		containers.Held(m.buses, in, "Microsoft.EventGrid", "topics", func(v *busData) (scope.Scope, string) {
			return v.info.Scope, v.info.Name
		}),
		containers.Held(m.domains, in, "Microsoft.EventGrid", "domains", func(v *domainData) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Domain.Subscription, ResourceGroup: v.Domain.ResourceGroup}, v.Domain.Name
		}),
		containers.Held(m.systemTopics, in, "Microsoft.EventGrid", "systemTopics", func(v *systemTopicData) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Topic.Subscription, ResourceGroup: v.Topic.ResourceGroup}, v.Topic.Name
		}),
		m.heldNamespace(in),
	), nil
}

// heldNamespace returns the id of an Event Grid namespace in the resource group
// in, or "".
func (m *Mock) heldNamespace(in scope.Scope) string {
	if in.ResourceGroup == "" {
		return ""
	}

	held := m.namespacesIn(in.Subscription, in.ResourceGroup)
	if len(held) == 0 {
		return ""
	}

	return idgen.AzureID(in.Subscription, in.ResourceGroup, "Microsoft.EventGrid", "namespaces", held[0].Name)
}

// AllDomains returns every domain of every subscription, for the resource inventory.
func (m *Mock) AllDomains() []driver.EventGridDomain {
	stored := m.domains.SortedValues()
	out := make([]driver.EventGridDomain, 0, len(stored))

	for i := range stored {
		out = append(out, stored[i].Domain.Clone())
	}

	return out
}

// AllSystemTopics returns every system topic of every subscription, for the resource inventory.
func (m *Mock) AllSystemTopics() []driver.EventGridSystemTopic {
	stored := m.systemTopics.SortedValues()
	out := make([]driver.EventGridSystemTopic, 0, len(stored))

	for i := range stored {
		out = append(out, stored[i].Topic.Clone())
	}

	return out
}

// AllNamespaces returns every namespace of every subscription, for the resource
// inventory.
func (m *Mock) AllNamespaces() []driver.EventGridNamespace {
	s := m.namespaces
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]driver.EventGridNamespace, 0, len(s.byID))
	for _, key := range slices.Sorted(maps.Keys(s.byID)) {
		out = append(out, *s.byID[key].view())
	}

	return out
}

// topicID is the ARM id of the topic name, or "".
func (m *Mock) topicID(name string) string {
	if b, ok := m.buses.Get(name); ok {
		return b.info.ARN
	}

	return ""
}
