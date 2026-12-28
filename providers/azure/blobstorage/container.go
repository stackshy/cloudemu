package blobstorage

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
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

// accountID is the ARM id of the storage account name, or "" for the default
// account, which is in no resource group.
func (m *Mock) accountID(ctx context.Context, name string) string {
	a, ok := m.accounts.Get(name)
	if !ok || a.ResourceGroup == "" {
		return ""
	}

	sub := cmp.Or(a.Subscription, scope.SubscriptionOr(ctx, m.opts.AccountID))

	return idgen.AzureID(sub, a.ResourceGroup, "Microsoft.Storage", "storageAccounts", a.Name)
}

// containerID is the ARM id of the container a store key names, or "".
func (m *Mock) containerID(ctx context.Context, key string) string {
	account, name := driver.SplitAzureContainerKey(key)

	return containers.ChildID(m.accountID(ctx, account), "blobServices/default/containers", name)
}
