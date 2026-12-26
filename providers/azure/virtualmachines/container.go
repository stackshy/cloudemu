package virtualmachines

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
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
