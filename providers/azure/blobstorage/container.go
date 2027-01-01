package blobstorage

import (
	"cmp"
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

// CheckContainerName refuses a name no container can have.
//
//cloudemu:nointercept a check of Create Container; no Azure operation
func (*Mock) CheckContainerName(container string) error {
	_, name := driver.SplitAzureContainerKey(container)

	switch {
	case driver.ValidAzureContainerName(name):
		return nil
	case !driver.AzureStorageNameLengthOK(name) && !strings.HasPrefix(name, "$"):
		return cerrors.NewReason(cerrors.InvalidArgument, "OutOfRangeInput",
			"The specified resource name length is not within the permissible limits.")
	default:
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidResourceName", "The specified resource name contains invalid characters.")
	}
}

// The public access levels of a container: list and read its blobs, or only read.
const (
	containerAccess = "container"
	blobAccess      = "blob"
)

// CheckAccessLevel refuses an unknown public access level.
//
//cloudemu:nointercept a check of Create Container and Set Container ACL; no Azure operation
func (*Mock) CheckAccessLevel(level string) error {
	switch level {
	case "", containerAccess, blobAccess:
		return nil
	default:
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidHeaderValue", "x-ms-blob-public-access must be container or blob")
	}
}

// CheckContainer returns NotFound for a container that does not exist.
//
//cloudemu:nointercept a check of Get Container Properties; no driver operation
func (m *Mock) CheckContainer(container string) error {
	if m.containers.Has(container) {
		return nil
	}

	return cerrors.NewReason(cerrors.NotFound, "ContainerNotFound", "container "+container+" not found")
}
