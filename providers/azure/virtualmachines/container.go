package virtualmachines

import (
	"cmp"
	"context"
	"errors"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const computeProvider = "Microsoft.Compute"

// Holds returns the id of a compute resource in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(m.heldPortable(in), m.heldNative(in)), nil
}

func group(sub, rg, name string) (at scope.Scope, resource string) {
	return scope.Scope{Subscription: sub, ResourceGroup: rg}, name
}

// heldPortable looks at the resources the portable model has: VMs, disks,
// snapshots, images and SSH keys.
func (m *Mock) heldPortable(in scope.Scope) string {
	return cmp.Or(
		containers.Held(m.instances, in, computeProvider, "virtualMachines",
			func(v *instanceData) (scope.Scope, string) { return group(v.Tags[subTag], v.ResourceGroup, v.ID) }),
		containers.Held(m.volumes, in, computeProvider, "disks",
			func(v *driver.VolumeInfo) (scope.Scope, string) { return group(v.Tags[subTag], v.Tags[rgTag], v.ID) }),
		containers.Held(m.snapshots, in, computeProvider, "snapshots",
			func(v *driver.SnapshotInfo) (scope.Scope, string) { return group(v.Tags[subTag], v.Tags[rgTag], v.ID) }),
		containers.Held(m.images, in, computeProvider, "images",
			func(v *driver.ImageInfo) (scope.Scope, string) { return group(v.Tags[subTag], v.Tags[rgTag], v.ID) }),
		containers.Held(m.keyPairs, in, computeProvider, "sshPublicKeys",
			func(v *driver.KeyPairInfo) (scope.Scope, string) { return group(v.Tags[subTag], v.Tags[rgTag], v.Name) }),
	)
}

// heldNative looks at the resources that only Azure has.
func (m *Mock) heldNative(in scope.Scope) string {
	return cmp.Or(
		containers.Held(m.scaleSets, in, computeProvider, "virtualMachineScaleSets",
			func(v *driver.ScaleSet) (scope.Scope, string) { return group(v.Subscription, v.ResourceGroup, v.Name) }),
		containers.Held(m.availabilitySets, in, computeProvider, "availabilitySets",
			func(v *driver.AzureAvailabilitySet) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.Held(m.proximityPlacementGroups, in, computeProvider, "proximityPlacementGroups",
			func(v *driver.AzureProximityPlacementGroup) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.Held(m.diskEncryptionSets, in, computeProvider, "diskEncryptionSets",
			func(v *driver.AzureDiskEncryptionSet) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.Held(m.hostGroups, in, computeProvider, "hostGroups",
			func(v *driver.AzureDedicatedHostGroup) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.Held(m.reservationGroups, in, computeProvider, "capacityReservationGroups",
			func(v *driver.AzureCapacityReservationGroup) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.Held(m.galleries, in, computeProvider, "galleries",
			func(v *driver.AzureGallery) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
	)
}

var (
	_ driver.AzureVMDeleter = (*Mock)(nil)
	_ scope.Member          = (*Mock)(nil)
)

// rgTag, subTag and publicKeyTag mirror the tag keys the ARM wire handlers
// for disks, snapshots, images and SSH public keys record the owning
// resource group, subscription and public key under (subTag also on VMs).
// They are duplicated here, not imported, because the driver layer must not
// depend on the wire server layer.
const (
	rgTag        = "cloudemu:azureRG"
	subTag       = "cloudemu:azureSub"
	publicKeyTag = "cloudemu:publicKey"
)

// DeleteInstances removes Azure VMs outright. Each VM gets the same teardown as
// TerminateInstances (disk deleteOption cascade, NIC detach, engine
// deprovision) and is then dropped from the store, because Azure has no
// terminated state: a deleted VM must not stay listed. A VM that is already
// terminated (by the portable TerminateInstances) is simply dropped.
//
//cloudemu:operation arm
func (m *Mock) DeleteInstances(ctx context.Context, instanceIDs []string) error {
	live := make([]string, 0, len(instanceIDs))

	for _, id := range instanceIDs {
		inst, ok := m.instances.Get(id)
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
		}

		if inst.State != driver.StateTerminated {
			live = append(live, id)
		}
	}

	var err error
	if len(live) > 0 {
		err = m.TerminateInstances(ctx, live)
	}

	// Drop only the VMs that reached terminated: a failed transition leaves
	// the VM in place so the caller can retry.
	for _, id := range instanceIDs {
		if inst, ok := m.instances.Get(id); ok && inst.State == driver.StateTerminated {
			armID := m.vmID(ctx, id)

			m.instances.Delete(id)
			m.sm.Remove(id)
			m.Extensions().DeletedID(ctx, nil, armID)
		}
	}

	return err
}

// PurgePhase implements scope.PurgePhaser.
func (*Mock) PurgePhase() int { return scope.PurgePhaseCompute }

// Purge tears down every compute resource recorded under the resource group in, in dependency order: VMs (which detach their
// NICs and settle their disks), scale sets, managed disks, snapshots, images
// and SSH public keys. Membership is a case-insensitive match on the resource
// group and the recorded subscription, so a same-named group in another
// subscription keeps its resources. A record with no subscription (created
// through the portable API) matches on the group alone. A disk in another
// group that was attached to a VM here keeps its own group and survives,
// detached.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.WithSubscription(ctx, in.Subscription)
	subscription, resourceGroup := in.Subscription, in.ResourceGroup

	var errs []error

	var vmIDs []string

	for id, inst := range m.instances.All() {
		if inGroup(inst.Tags[subTag], inst.ResourceGroup, subscription, resourceGroup) {
			vmIDs = append(vmIDs, id)
		}
	}

	if len(vmIDs) > 0 {
		errs = append(errs, m.DeleteInstances(ctx, vmIDs))
	}

	for key, s := range m.scaleSets.All() {
		if inGroup(s.Subscription, s.ResourceGroup, subscription, resourceGroup) {
			m.scaleSets.Delete(key)
		}
	}

	for id, v := range m.volumes.All() {
		if inGroup(v.Tags[subTag], v.Tags[rgTag], subscription, resourceGroup) {
			errs = append(errs, m.DeleteVolume(ctx, id))
		}
	}

	purgeTagged(m.snapshots, subscription, resourceGroup, func(s *driver.SnapshotInfo) map[string]string { return s.Tags })
	purgeTagged(m.images, subscription, resourceGroup, func(i *driver.ImageInfo) map[string]string { return i.Tags })
	purgeTagged(m.keyPairs, subscription, resourceGroup, func(k *driver.KeyPairInfo) map[string]string { return k.Tags })

	m.purgeScopedStores(subscription, resourceGroup)

	return errors.Join(errs...)
}

// purgeScopedStores drops the resource-group-scoped Azure resources
// (availability sets, placement groups, encryption sets, host groups, capacity
// reservations and galleries, with their children) of resourceGroup.
func (m *Mock) purgeScopedStores(subscription, resourceGroup string) {
	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	purgeScoped(m.availabilitySets, subscription, resourceGroup,
		func(v *driver.AzureAvailabilitySet) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.proximityPlacementGroups, subscription, resourceGroup,
		func(v *driver.AzureProximityPlacementGroup) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.diskEncryptionSets, subscription, resourceGroup,
		func(v *driver.AzureDiskEncryptionSet) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.dedicatedHosts, subscription, resourceGroup,
		func(v *driver.AzureDedicatedHost) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.hostGroups, subscription, resourceGroup,
		func(v *driver.AzureDedicatedHostGroup) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.capacityReservations, subscription, resourceGroup,
		func(v *driver.AzureCapacityReservation) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.reservationGroups, subscription, resourceGroup,
		func(v *driver.AzureCapacityReservationGroup) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.galleryImageVersions, subscription, resourceGroup,
		func(v *driver.AzureGalleryImageVersion) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.galleryImages, subscription, resourceGroup,
		func(v *driver.AzureGalleryImage) (string, string) { return v.Subscription, v.ResourceGroup })
	purgeScoped(m.galleries, subscription, resourceGroup,
		func(v *driver.AzureGallery) (string, string) { return v.Subscription, v.ResourceGroup })
}

// purgeScoped deletes every record in store that owner places in
// resourceGroup of subscription.
func purgeScoped[T any](store *memstore.Store[*T], subscription, resourceGroup string, owner func(*T) (string, string)) {
	for key, v := range store.All() {
		if sub, rg := owner(v); inGroup(sub, rg, subscription, resourceGroup) {
			store.Delete(key)
		}
	}
}

// purgeTagged deletes every record in store whose resource-group and
// subscription tags place it in resourceGroup of subscription.
func purgeTagged[T any](
	store *memstore.Store[*T], subscription, resourceGroup string, tags func(*T) map[string]string,
) {
	for key, v := range store.All() {
		t := tags(v)
		if inGroup(t[subTag], t[rgTag], subscription, resourceGroup) {
			store.Delete(key)
		}
	}
}

// inGroup reports whether a record created in recordedSub/recordedRG belongs to
// resourceGroup of subscription, using the same rule as the scoped services.
func inGroup(recordedSub, recordedRG, subscription, resourceGroup string) bool {
	return scope.Scope{Subscription: recordedSub, ResourceGroup: recordedRG}.InResourceGroup(subscription, resourceGroup)
}

// The tags that record the ARM name of a disk, snapshot, image or key.
const (
	diskNameTag     = "cloudemu:azureDiskName"
	snapshotNameTag = "cloudemu:azureSnapshotName"
	imageNameTag    = "cloudemu:azureImageName"
	sshKeyNameTag   = "cloudemu:azureSSHKeyName"
)

// taggedID is the ARM id of a resource whose group and name are in its tags, or
// "" when it was not created through ARM.
func (m *Mock) taggedID(ctx context.Context, tags map[string]string, nameTag, kind string) string {
	rg, name := tags[rgTag], tags[nameTag]
	if rg == "" || name == "" {
		return ""
	}

	return resourceID(cmp.Or(tags[subTag], scope.SubscriptionOr(ctx, m.opts.AccountID)), rg, kind, name)
}

func (m *Mock) vmID(ctx context.Context, id string) string {
	inst, ok := m.instances.Get(id)
	if !ok || inst.ResourceGroup == "" {
		return ""
	}

	return armResourceIDIn(cmp.Or(inst.Tags[subTag], scope.SubscriptionOr(ctx, m.opts.AccountID)), inst)
}

func (m *Mock) volumeID(ctx context.Context, id string) string {
	v, ok := m.volumes.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, v.Tags, diskNameTag, "disks")
}

func (m *Mock) snapshotID(ctx context.Context, id string) string {
	s, ok := m.snapshots.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, s.Tags, snapshotNameTag, "snapshots")
}

func (m *Mock) imageID(ctx context.Context, id string) string {
	i, ok := m.images.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, i.Tags, imageNameTag, "images")
}

func (m *Mock) keyPairID(ctx context.Context, name string) string {
	_, k, ok := m.findKeyPair(name)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, k.Tags, sshKeyNameTag, "sshPublicKeys")
}
