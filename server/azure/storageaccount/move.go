package storageaccount

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// CheckMove reports whether id is a storage account in the id's own resource
// group (resourcegroups.ResourceMover). Account names are global, so the
// target group can never already hold an account of the same name.
func (h *Handler) CheckMove(ctx context.Context, id string, _ resourcegroups.MoveTarget) (bool, error) {
	if h.accounts == nil || h.mover == nil {
		return false, nil
	}

	rp, ok := accountPath(id)
	if !ok {
		return false, nil
	}

	// Account names are lower-case only, so a re-cased id still names it.
	a, err := h.accounts.GetStorageAccount(ctx, strings.ToLower(rp.ResourceName))
	if cerrors.IsNotFound(err) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return inScope(&a, &rp), nil
}

// MoveResource re-homes the storage account id into target. Its containers,
// blobs, keys, queues, tables and settings move with it.
func (h *Handler) MoveResource(ctx context.Context, id string, target resourcegroups.MoveTarget) error {
	rp, ok := accountPath(id)
	if !ok || h.mover == nil {
		return cerrors.Newf(cerrors.InvalidArgument, "%q is not a movable storage account id", id)
	}

	return h.mover.MoveStorageAccount(ctx, strings.ToLower(rp.ResourceName), target.Subscription, target.ResourceGroup)
}

// accountPath parses id as a top-level storageAccounts resource id.
func accountPath(id string) (azurearm.ResourcePath, bool) {
	rp, ok := azurearm.ParsePath(id)
	if !ok || rp.ResourceGroup == "" || rp.ResourceName == "" || rp.Depth != 1 {
		return azurearm.ResourcePath{}, false
	}

	if !strings.EqualFold(rp.Provider, providerName) || !strings.EqualFold(rp.ResourceType, resourceType) {
		return azurearm.ResourcePath{}, false
	}

	return rp, true
}
