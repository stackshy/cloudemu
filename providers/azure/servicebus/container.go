package servicebus

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a namespace in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.namespaces, in, "Microsoft.ServiceBus", "namespaces", func(v *namespaceState) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}

// AllNamespaces returns every namespace of every subscription, for the resource
// inventory.
func (m *Mock) AllNamespaces() []driver.AzureNamespace {
	stored := m.namespaces.SortedValues()
	out := make([]driver.AzureNamespace, 0, len(stored))

	for _, ns := range stored {
		out = append(out, *ns.namespace())
	}

	return out
}
