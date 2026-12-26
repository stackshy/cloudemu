package armdeployments

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a deployment of the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.store, in, "Microsoft.Resources", "deployments", func(v *driver.Deployment) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
