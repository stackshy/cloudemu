package managedlustre

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/managedlustre/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a file system in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.store, in, "Microsoft.StorageCache", "amlFilesystems", func(v *driver.AmlFilesystem) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
