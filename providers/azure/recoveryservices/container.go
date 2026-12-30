package recoveryservices

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/recoveryservices/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a vault in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.vaults, in, "Microsoft.RecoveryServices", "vaults", func(v *driver.Vault) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
