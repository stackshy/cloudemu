package functions

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// Holds returns the id of a site or App Service plan in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(
		containers.Held(m.sites, in, "Microsoft.Web", "sites", func(v *driver.SiteMeta) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.Held(m.plans, in, "Microsoft.Web", "serverfarms", func(v *driver.AppServicePlan) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
	), nil
}
