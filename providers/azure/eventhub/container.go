package eventhub

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a namespace in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.namespaces, in, "Microsoft.EventHub", "namespaces", func(v *namespaceData) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Namespace.Subscription, ResourceGroup: v.Namespace.ResourceGroup}, v.Namespace.Name
	}), nil
}

// AllNamespaces returns every namespace of every subscription, for the resource inventory.
func (m *Mock) AllNamespaces() []driver.Namespace {
	stored := m.namespaces.SortedValues()
	out := make([]driver.Namespace, 0, len(stored))

	for i := range stored {
		out = append(out, stored[i].Namespace.Clone())
	}

	return out
}

// ruleID is the ARM id of the authorization rule name of a namespace or hub.
func ruleID(owner driver.RuleOwner, name string) string {
	ns := owner.Namespace
	id := idgen.AzureID(ns.Subscription, ns.ResourceGroup, "Microsoft.EventHub", "namespaces", ns.Name)

	if owner.Hub != "" {
		id = containers.ChildID(id, "eventhubs", owner.Hub)
	}

	return containers.ChildID(id, "authorizationRules", name)
}
