package managedidentity

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/managedidentity/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of an identity in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.store, in, "Microsoft.ManagedIdentity", "userAssignedIdentities",
		func(v *driver.Identity) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}
