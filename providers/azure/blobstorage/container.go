package blobstorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Holds returns the id of a storage account in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.accounts, in, "Microsoft.Storage", "storageAccounts",
		func(v *driver.StorageAccountRef) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}
