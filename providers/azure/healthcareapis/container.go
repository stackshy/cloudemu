package healthcareapis

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/healthcareapis/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a workspace in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.workspaces, in, "Microsoft.HealthcareApis", "workspaces", func(v *driver.Workspace) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
