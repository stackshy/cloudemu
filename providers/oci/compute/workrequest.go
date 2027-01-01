package compute

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	operationLaunch    = "LAUNCH_INSTANCE"
	operationTerminate = "TERMINATE_INSTANCE"
	operationUpdate    = "UPDATE_INSTANCE"
	// The prefix of the operation types that name the action they ran.
	operationInstanceAction = "INSTANCE_ACTION_"
	operationPoolAction     = "INSTANCE_POOL_"
)

// The describe functions of the methods marked //cloudemu:operation. They run
// after the call, so a work request is listed in the compartment its resource
// ended up in. A deleted resource has none any more: its work request is
// listed in the compartment of the call.

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) runInstancesOperation(
	_ context.Context, _ driver.InstanceConfig, _ int, out []driver.Instance,
) (opdriver.Start, bool) {
	ids := make([]string, 0, len(out))
	for i := range out {
		ids = append(ids, out[i].ID)
	}

	return m.instancesWork(operationLaunch, ociwork.Created, ids)
}

func (m *Mock) launchFromInstanceConfigurationOperation(
	_ context.Context, _ string, _ *driver.OCILaunchSpec, out *driver.Instance,
) (opdriver.Start, bool) {
	return m.instancesWork(operationLaunch, ociwork.Created, []string{out.ID})
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) launchOCIInstanceOperation(_ context.Context, _ driver.OCILaunch, out *driver.Instance) (opdriver.Start, bool) {
	return m.instancesWork(operationLaunch, ociwork.Created, []string{out.ID})
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) updateOCIInstanceOperation(
	_ context.Context, id string, _ driver.OCIInstanceUpdate, _ *driver.Instance,
) (opdriver.Start, bool) {
	return m.instancesWork(operationUpdate, ociwork.Updated, []string{id})
}

func (m *Mock) startInstancesOperation(_ context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesWork(operationInstanceAction+"START", ociwork.Updated, instanceIDs)
}

func (m *Mock) stopInstancesOperation(_ context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesWork(operationInstanceAction+"STOP", ociwork.Updated, instanceIDs)
}

func (m *Mock) rebootInstancesOperation(_ context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesWork(operationInstanceAction+"RESET", ociwork.Updated, instanceIDs)
}

func (m *Mock) softStopInstanceOperation(_ context.Context, id string) (opdriver.Start, bool) {
	return m.instancesWork(operationInstanceAction+"SOFTSTOP", ociwork.Updated, []string{id})
}

func (m *Mock) softResetInstanceOperation(_ context.Context, id string) (opdriver.Start, bool) {
	return m.instancesWork(operationInstanceAction+"SOFTRESET", ociwork.Updated, []string{id})
}

func (m *Mock) modifyInstanceOperation(_ context.Context, instanceID string, _ driver.ModifyInstanceInput) (opdriver.Start, bool) {
	return m.instancesWork(operationUpdate, ociwork.Updated, []string{instanceID})
}

func (m *Mock) terminateInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	if len(instanceIDs) == 0 {
		return opdriver.Start{}, false
	}

	return m.work(m.callCompartment(ctx), operationTerminate, ociwork.Deleted, instanceIDs), true
}

func (m *Mock) terminateInstanceOperation(ctx context.Context, id string, _ bool) (opdriver.Start, bool) {
	return m.deletedWork(ctx, operationTerminate, id)
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) createVolumeOperation(_ context.Context, _ driver.VolumeConfig, out *driver.VolumeInfo) (opdriver.Start, bool) {
	return m.createdWork("CREATE_VOLUME", out.ID)
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) createVolumeFromOperation(
	_ context.Context, _ driver.VolumeConfig, _ driver.OCISourceDetails, out *driver.VolumeInfo,
) (opdriver.Start, bool) {
	return m.createdWork("CREATE_VOLUME", out.ID)
}

func (m *Mock) deleteVolumeOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DELETE_VOLUME", id)
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) attachVolumeToInstanceOperation(
	_ context.Context, _ driver.OCIVolumeAttachment, out *driver.OCIVolumeAttachment,
) (opdriver.Start, bool) {
	return m.createdWork("ATTACH_VOLUME", out.ID)
}

func (m *Mock) detachVolumeAttachmentOperation(ctx context.Context, attachmentID string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DETACH_VOLUME", attachmentID)
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) createBootVolumeOperation(_ context.Context, _ driver.OCIBootVolume, out *driver.OCIBootVolume) (opdriver.Start, bool) {
	return m.createdWork("CREATE_BOOT_VOLUME", out.ID)
}

func (m *Mock) deleteBootVolumeOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DELETE_BOOT_VOLUME", id)
}

func (m *Mock) attachBootVolumeOperation(_ context.Context, _, _, _ string, out *driver.OCIBootVolumeAttachment) (opdriver.Start, bool) {
	return m.createdWork("ATTACH_BOOT_VOLUME", out.ID)
}

func (m *Mock) detachBootVolumeOperation(ctx context.Context, attachmentID string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DETACH_BOOT_VOLUME", attachmentID)
}

func (m *Mock) attachVNICOperation(
	_ context.Context, _, _, _, _ string, _ []string, out *driver.OCIVNICAttachment,
) (opdriver.Start, bool) {
	return m.createdWork("ATTACH_VNIC", out.ID)
}

func (m *Mock) detachVNICOperation(ctx context.Context, attachmentID string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DETACH_VNIC", attachmentID)
}

// A boot volume backup is reported as a volume backup too.
func (m *Mock) createVolumeBackupOperation(
	_ context.Context, _, _, _ string, _ bool, _ map[string]string, out *driver.SnapshotInfo,
) (opdriver.Start, bool) {
	return m.backupWork(m.compartmentOf(out.ID), "CREATE_VOLUME_BACKUP", ociwork.Created, out.ID), true
}

func (m *Mock) deleteSnapshotOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.backupWork(m.callCompartment(ctx), "DELETE_VOLUME_BACKUP", ociwork.Deleted, id), true
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) createVolumeGroupOperation(_ context.Context, _ driver.OCIVolumeGroup, out *driver.OCIVolumeGroup) (opdriver.Start, bool) {
	return m.createdWork("CREATE_VOLUME_GROUP", out.ID)
}

func (m *Mock) deleteVolumeGroupOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DELETE_VOLUME_GROUP", id)
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) createImageOperation(_ context.Context, _ driver.ImageConfig, out *driver.ImageInfo) (opdriver.Start, bool) {
	return m.createdWork("CREATE_IMAGE", out.ID)
}

func (m *Mock) deregisterImageOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DELETE_IMAGE", id)
}

//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) createInstanceConfigurationOperation(
	_ context.Context, _ string, _ driver.OCILaunchSpec, _ map[string]string, out *driver.OCIInstanceConfiguration,
) (opdriver.Start, bool) {
	return m.createdWork("CREATE_INSTANCE_CONFIGURATION", out.ID)
}

func (m *Mock) saveInstanceConfigurationOperation(
	_ context.Context, _ driver.OCIInstanceConfigurationSpec, out *driver.OCIInstanceConfiguration,
) (opdriver.Start, bool) {
	return m.createdWork("CREATE_INSTANCE_CONFIGURATION", out.ID)
}

func (m *Mock) deleteInstanceConfigurationOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "DELETE_INSTANCE_CONFIGURATION", id)
}

func (m *Mock) createInstancePoolOperation(
	_ context.Context, _, _ string, _ int, _ []driver.OCIPoolPlacement, _ map[string]string, out *driver.OCIInstancePool,
) (opdriver.Start, bool) {
	return m.createdWork("CREATE_INSTANCE_POOL", out.ID)
}

func (m *Mock) updateInstancePoolOperation(
	_ context.Context, id string, _ driver.OCIUpdate, _ int, _ *driver.OCIInstancePool,
) (opdriver.Start, bool) {
	return m.updatedWork("UPDATE_INSTANCE_POOL", id)
}

func (m *Mock) instancePoolActionOperation(_ context.Context, id, action string, _ *driver.OCIInstancePool) (opdriver.Start, bool) {
	return m.updatedWork(operationPoolAction+action, id)
}

func (m *Mock) terminateInstancePoolOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deletedWork(ctx, "TERMINATE_INSTANCE_POOL", id)
}

func (m *Mock) moveOCIResourceOperation(ctx context.Context, _, id, compartmentID string) (opdriver.Start, bool) {
	return m.changeCompartmentOperation(ctx, id, compartmentID)
}

func (m *Mock) changeCompartmentOperation(_ context.Context, id, _ string) (opdriver.Start, bool) {
	return m.updatedWork("CHANGE_"+strings.ToUpper(idgen.OCIDType(id))+"_COMPARTMENT", id)
}

func (m *Mock) instancesWork(operation, action string, ids []string) (opdriver.Start, bool) {
	if len(ids) == 0 {
		return opdriver.Start{}, false
	}

	return m.work(m.compartmentOf(ids[0]), operation, action, ids), true
}

func (m *Mock) createdWork(operation, id string) (opdriver.Start, bool) {
	return m.work(m.compartmentOf(id), operation, ociwork.Created, []string{id}), true
}

func (m *Mock) updatedWork(operation, id string) (opdriver.Start, bool) {
	return m.work(m.compartmentOf(id), operation, ociwork.Updated, []string{id}), true
}

func (m *Mock) deletedWork(ctx context.Context, operation, id string) (opdriver.Start, bool) {
	return m.work(m.callCompartment(ctx), operation, ociwork.Deleted, []string{id}), true
}

// work describes an operation on resources whose entity type is the type
// segment of their OCID.
func (m *Mock) work(compartmentID, operation, action string, ids []string) opdriver.Start {
	resources := make([]opdriver.Resource, 0, len(ids))
	for _, id := range ids {
		resources = append(resources, opdriver.Resource{Type: idgen.OCIDType(id), ID: id, Action: action})
	}

	return ociwork.Request(m.opts, "compute", compartmentID, operation, resources...)
}

func (m *Mock) backupWork(compartmentID, operation, action, id string) opdriver.Start {
	return ociwork.Request(m.opts, "compute", compartmentID, operation,
		opdriver.Resource{Type: typeVolumeBackup, ID: id, Action: action})
}
