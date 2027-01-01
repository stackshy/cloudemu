package containerapps

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/containerapps/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of an environment, app or job in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(
		containers.HeldValue(m.envs, in, "Microsoft.App", "managedEnvironments", func(v *driver.Environment) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.HeldValue(m.apps, in, "Microsoft.App", "containerApps", func(v *driver.ContainerApp) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.HeldValue(m.jobs, in, "Microsoft.App", "jobs", func(v *driver.Job) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
	), nil
}
