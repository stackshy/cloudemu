package databricks

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a workspace or access connector in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(
		containers.Held(m.workspaces, in, "Microsoft.Databricks", "workspaces", func(v *driver.Workspace) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.Held(m.accessConnectors, in, "Microsoft.Databricks", "accessConnectors",
			func(v *driver.AccessConnector) (scope.Scope, string) {
				return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
			}),
	), nil
}
