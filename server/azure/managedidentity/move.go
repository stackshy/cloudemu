package managedidentity

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// CheckMove reports whether id is a user-assigned identity this handler holds
// and whether it can move into target (resourcegroups.ResourceMover).
func (h *Handler) CheckMove(ctx context.Context, id string, target resourcegroups.MoveTarget) (bool, error) {
	rp, ok := identityPath(id)
	if !ok {
		return false, nil
	}

	err := h.store.CheckMove(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		target.Subscription, target.ResourceGroup)
	if cerrors.IsNotFound(err) {
		return false, nil
	}

	return true, err
}

// MoveResource re-homes the identity id, with its federated identity
// credentials, into target. Its clientId, principalId and tenantId stay the
// same, as they do on a real move.
func (h *Handler) MoveResource(ctx context.Context, id string, target resourcegroups.MoveTarget) error {
	rp, ok := identityPath(id)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "%q is not a user-assigned identity id", id)
	}

	return h.store.Move(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		target.Subscription, target.ResourceGroup)
}

// identityPath parses id as a top-level userAssignedIdentities resource id.
func identityPath(id string) (azurearm.ResourcePath, bool) {
	rp, ok := azurearm.ParsePath(id)
	if !ok || rp.ResourceGroup == "" || rp.ResourceName == "" || rp.Depth != 1 {
		return azurearm.ResourcePath{}, false
	}

	if !strings.EqualFold(rp.Provider, providerName) || !strings.EqualFold(rp.ResourceType, resourceType) {
		return azurearm.ResourcePath{}, false
	}

	return rp, true
}
