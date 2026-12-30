package insightscomponents

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a component in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.store, in, "Microsoft.Insights", "components", func(v *driver.Component) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}

// AllComponents returns every component of every subscription, for the resource inventory.
func (m *Mock) AllComponents() []driver.Component {
	stored := m.store.SortedValues()
	out := make([]driver.Component, 0, len(stored))

	for i := range stored {
		out = append(out, stored[i].Clone())
	}

	return out
}
