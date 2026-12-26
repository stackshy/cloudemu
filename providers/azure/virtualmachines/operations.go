package virtualmachines

import (
	"context"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	providerNamespace = "Microsoft.Compute"

	// operationLocation is the location in the poll URL of a compute operation.
	operationLocation = "eastus"

	typeScaleSets         = "virtualMachineScaleSets"
	typeGalleries         = "galleries"
	typeHostGroups        = "hostGroups"
	typeReservationGroups = "capacityReservationGroups"
)

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

// acceptedOperation describes an operation ARM accepts with 202, with one URL
// in Azure-AsyncOperation and Location.
func (m *Mock) acceptedOperation(ctx context.Context, verb, target string) opdriver.Start {
	path := m.operationPath(ctx)
	s := opdriver.ARMStart(path, providerNamespace, verb, target)
	s.ResultPath = path

	return s
}

// putOperation describes a PUT that answers with the resource and
// Azure-AsyncOperation.
func (m *Mock) putOperation(ctx context.Context, target string) opdriver.Start {
	return opdriver.ARMStart(m.operationPath(ctx), providerNamespace, "createOrUpdate", target)
}

func (m *Mock) operationPath(ctx context.Context) string {
	return idgen.AzureOperationPath(scope.SubscriptionOr(ctx, m.opts.AccountID), operationLocation, providerNamespace, idgen.UUID())
}

// instanceTarget is the ARM id of a VM, or its driver id once it is deleted.
func (m *Mock) instanceTarget(id string) string {
	if inst, ok := m.instances.Get(id); ok {
		return m.armResourceID(inst)
	}

	return id
}

// resourceID is the ARM id of a compute resource: its type and name, then
// those of each child.
func resourceID(sub, rg string, segments ...string) string {
	return "/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/" + providerNamespace + "/" + strings.Join(segments, "/")
}

func (m *Mock) deleteInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	if len(instanceIDs) == 0 {
		return opdriver.Start{}, false
	}

	return m.acceptedOperation(ctx, "delete", m.instanceTarget(instanceIDs[0])), true
}

func (m *Mock) terminateInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	if len(instanceIDs) == 0 {
		return opdriver.Start{}, false
	}

	return m.acceptedOperation(ctx, "delete", m.instanceTarget(instanceIDs[0])), true
}

func (m *Mock) startInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	if len(instanceIDs) == 0 {
		return opdriver.Start{}, false
	}

	return m.acceptedOperation(ctx, "start", m.instanceTarget(instanceIDs[0])), true
}

func (m *Mock) stopInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	if len(instanceIDs) == 0 {
		return opdriver.Start{}, false
	}

	return m.acceptedOperation(ctx, "powerOff", m.instanceTarget(instanceIDs[0])), true
}

func (m *Mock) rebootInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	if len(instanceIDs) == 0 {
		return opdriver.Start{}, false
	}

	return m.acceptedOperation(ctx, "restart", m.instanceTarget(instanceIDs[0])), true
}

func (m *Mock) powerOffOperation(ctx context.Context, instanceID string) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "powerOff", m.instanceTarget(instanceID)), true
}

func (m *Mock) deallocateOperation(ctx context.Context, instanceID string) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "deallocate", m.instanceTarget(instanceID)), true
}

func (m *Mock) assessPatchesOperation(ctx context.Context, instanceID string, _ time.Time) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "assessPatches", m.instanceTarget(instanceID)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createVolumeOperation(ctx context.Context, _ driver.VolumeConfig, out *driver.VolumeInfo) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "createOrUpdate", out.ID), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateVolumeOperation(
	ctx context.Context, _ string, _ driver.VolumeConfig, out *driver.VolumeInfo,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "createOrUpdate", out.ID), true
}

func (m *Mock) deleteVolumeOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete", id), true
}

func (m *Mock) createSnapshotOperation(ctx context.Context, _ driver.SnapshotConfig, out *driver.SnapshotInfo) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "createOrUpdate", out.ID), true
}

func (m *Mock) deleteSnapshotOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete", id), true
}

func (m *Mock) deregisterImageOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete", id), true
}

func (m *Mock) powerScaleSetOperation(
	ctx context.Context, subscription, resourceGroup, vmssName, action string, _ []string,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, action, resourceID(subscription, resourceGroup, typeScaleSets, vmssName)), true
}

func (m *Mock) powerScaleSetVMOperation(
	ctx context.Context, subscription, resourceGroup, vmssName, instanceID, action string,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, action,
		resourceID(subscription, resourceGroup, typeScaleSets, vmssName, "virtualMachines", instanceID)), true
}

func (m *Mock) deleteScaleSetOperation(ctx context.Context, subscription, resourceGroup, name string) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete", resourceID(subscription, resourceGroup, typeScaleSets, name)), true
}

func (m *Mock) deleteScaleSetVMOperation(
	ctx context.Context, subscription, resourceGroup, vmssName, instanceID string,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete",
		resourceID(subscription, resourceGroup, typeScaleSets, vmssName, "virtualMachines", instanceID)), true
}

func (m *Mock) deleteGalleryOperation(ctx context.Context, subscription, resourceGroup, name string) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete",
		resourceID(subscription, resourceGroup, typeGalleries, name)), true
}

func (m *Mock) deleteGalleryImageOperation(
	ctx context.Context, subscription, resourceGroup, gallery, name string,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete",
		resourceID(subscription, resourceGroup, typeGalleries, gallery, "images", name)), true
}

func (m *Mock) deleteGalleryImageVersionOperation(
	ctx context.Context, subscription, resourceGroup, gallery, image, name string,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete",
		resourceID(subscription, resourceGroup, typeGalleries, gallery, "images", image, "versions", name)), true
}

func (m *Mock) deleteDedicatedHostOperation(
	ctx context.Context, subscription, resourceGroup, group, name string,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete",
		resourceID(subscription, resourceGroup, typeHostGroups, group, "hosts", name)), true
}

func (m *Mock) deleteCapacityReservationOperation(
	ctx context.Context, subscription, resourceGroup, group, name string,
) (opdriver.Start, bool) {
	return m.acceptedOperation(ctx, "delete",
		resourceID(subscription, resourceGroup, typeReservationGroups, group, "capacityReservations", name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putGalleryOperation(ctx context.Context, _ driver.AzureGallery, out *driver.AzureGallery) (opdriver.Start, bool) {
	return m.putOperation(ctx, resourceID(out.Subscription, out.ResourceGroup, typeGalleries, out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putGalleryImageOperation(
	ctx context.Context, _ driver.AzureGalleryImage, out *driver.AzureGalleryImage,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, resourceID(out.Subscription, out.ResourceGroup, typeGalleries, out.Gallery, "images", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putGalleryImageVersionOperation(
	ctx context.Context, _ driver.AzureGalleryImageVersion, out *driver.AzureGalleryImageVersion,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, resourceID(out.Subscription, out.ResourceGroup, typeGalleries, out.Gallery,
		"images", out.Image, "versions", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putDedicatedHostOperation(
	ctx context.Context, _ driver.AzureDedicatedHost, out *driver.AzureDedicatedHost,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, resourceID(out.Subscription, out.ResourceGroup, typeHostGroups, out.HostGroup, "hosts", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putCapacityReservationOperation(
	ctx context.Context, _ driver.AzureCapacityReservation, out *driver.AzureCapacityReservation,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, resourceID(out.Subscription, out.ResourceGroup, typeReservationGroups, out.Group,
		"capacityReservations", out.Name)), true
}
