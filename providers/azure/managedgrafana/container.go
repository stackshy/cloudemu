package managedgrafana

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/managedgrafana/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a Grafana in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.store, in, "Microsoft.Dashboard", "grafana", func(v *driver.Grafana) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
