package virtualmachines

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureDiskEncryptionSets = (*Mock)(nil)

// Disk encryption set encryption types real Azure accepts.
const (
	desTypeAtRestCustomer             = "EncryptionAtRestWithCustomerKey"
	desTypeAtRestPlatformAndCustomer  = "EncryptionAtRestWithPlatformAndCustomerKeys"
	desTypeConfidentialVMCustomerKeys = "ConfidentialVmEncryptedWithCustomerKey"
)

func cloneDES(in *driver.AzureDiskEncryptionSet) driver.AzureDiskEncryptionSet {
	out := *in
	out.Tags = maps.Clone(in.Tags)

	if in.Identity != nil {
		id := *in.Identity
		id.UserAssigned = maps.Clone(in.Identity.UserAssigned)
		out.Identity = &id
	}

	return out
}

// PutDiskEncryptionSet creates or replaces a disk encryption set. An empty
// encryption type defaults to EncryptionAtRestWithCustomerKey. A system-assigned
// identity gets a stable principal and tenant id, minted from the set's
// identity so it is the same across reads and updates.
//
//nolint:gocritic // des mirrors the interface's by-value request payload.
func (m *Mock) PutDiskEncryptionSet(
	_ context.Context, des driver.AzureDiskEncryptionSet,
) (*driver.AzureDiskEncryptionSet, error) {
	if des.EncryptionType == "" {
		des.EncryptionType = desTypeAtRestCustomer
	}

	switch des.EncryptionType {
	case desTypeAtRestCustomer, desTypeAtRestPlatformAndCustomer, desTypeConfidentialVMCustomerKeys:
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "encryptionType %q is invalid", des.EncryptionType)
	}

	des.Identity = resolveIdentity(des.Identity, "des/"+scopedKey(des.Subscription, des.ResourceGroup, des.Name))

	stored := cloneDES(&des)
	m.diskEncryptionSets.Set(scopedKey(des.Subscription, des.ResourceGroup, des.Name), &stored)

	out := cloneDES(&stored)

	return &out, nil
}

// GetDiskEncryptionSet returns one disk encryption set.
func (m *Mock) GetDiskEncryptionSet(
	_ context.Context, subscription, resourceGroup, name string,
) (*driver.AzureDiskEncryptionSet, error) {
	des, ok := m.diskEncryptionSets.Get(scopedKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "disk encryption set %q not found", name)
	}

	out := cloneDES(des)

	return &out, nil
}

// ListDiskEncryptionSets lists the sets of a subscription, optionally narrowed
// to one resource group.
func (m *Mock) ListDiskEncryptionSets(
	_ context.Context, subscription, resourceGroup string,
) ([]driver.AzureDiskEncryptionSet, error) {
	return sortedClones(m.diskEncryptionSets.All(), cloneDES, func(d *driver.AzureDiskEncryptionSet) bool {
		return inScope(d.Subscription, d.ResourceGroup, subscription, resourceGroup)
	}), nil
}

// DeleteDiskEncryptionSet removes a disk encryption set.
func (m *Mock) DeleteDiskEncryptionSet(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/diskEncryptionSets", name)

	if !m.diskEncryptionSets.Delete(scopedKey(subscription, resourceGroup, name)) {
		return cerrors.Newf(cerrors.NotFound, "disk encryption set %q not found", name)
	}

	return nil
}

// AllDiskEncryptionSets lists every set across subscriptions, for the
// cross-service inventory.
func (m *Mock) AllDiskEncryptionSets(_ context.Context) ([]driver.AzureDiskEncryptionSet, error) {
	return sortedClones(m.diskEncryptionSets.All(), cloneDES, nil), nil
}
