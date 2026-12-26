package sqlvirtualmachine

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/sqlvirtualmachine/driver"
)

// Holds returns the id of a SQL virtual machine in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.store, in, "Microsoft.SqlVirtualMachine", "sqlVirtualMachines",
		func(v *driver.Record) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}
