package compute

import (
	"cmp"
	"context"
	"encoding/json"
	"path"

	"github.com/stackshy/cloudemu/v2/internal/computeop"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// gcpName is the name a resource has in the API: the one in tag, or the last
// part of its driver id for a resource the Go API made without one.
func gcpName(tags map[string]string, tag, id string) string {
	return cmp.Or(tags[tag], path.Base(id))
}

func (m *Mock) operation(ctx context.Context, c computeop.Change) (opdriver.Start, bool) { //nolint:gocritic // passed on as is
	return computeop.Describe(ctx, m.opts.Clock.Now(), c)
}

func (m *Mock) instanceOperation(ctx context.Context, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Collection: "instances", TargetID: idgen.GCPNumericID(id), Type: opType}

	if inst, ok := m.instances.Get(id); ok {
		c.Project, c.Scope = m.ownerOf(inst.Tags), computeop.ScopeOf(cmp.Or(inst.Tags[gcpZoneTagKey], m.opts.Region+"-a"))
		c.Name = gcpName(inst.Tags, driver.GCPNameTag, id)
	}

	return m.operation(ctx, c)
}

// instancesOperation is the operation of a change to several instances, which
// only the Go API makes in one call. It names the first.
func (m *Mock) instancesOperation(ctx context.Context, ids []string, opType string) (opdriver.Start, bool) {
	if len(ids) == 0 {
		return opdriver.Start{}, false
	}

	return m.instanceOperation(ctx, ids[0], opType)
}

func (m *Mock) diskOperation(ctx context.Context, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Collection: "disks", TargetID: idgen.GCPNumericID(id), Type: opType}

	if v, ok := m.volumes.Get(id); ok {
		c.Project, c.Scope = m.ownerOf(v.Tags), computeop.ScopeOf(cmp.Or(v.AvailabilityZone, m.opts.Region+"-a"))
		c.Name = gcpName(v.Tags, driver.GCPDiskNameTag, id)
	}

	return m.operation(ctx, c)
}

func (m *Mock) snapshotOperation(ctx context.Context, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Scope: computeop.ScopeGlobal, Collection: "snapshots", TargetID: idgen.GCPNumericID(id), Type: opType}

	if s, ok := m.snapshots.Get(id); ok {
		c.Project, c.Name = m.ownerOf(s.Tags), gcpName(s.Tags, driver.GCPSnapshotNameTag, id)
	}

	return m.operation(ctx, c)
}

func (m *Mock) imageOperation(ctx context.Context, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Scope: computeop.ScopeGlobal, Collection: "images", TargetID: idgen.GCPNumericID(id), Type: opType}

	if img, ok := m.images.Get(id); ok {
		c.Project, c.Name = m.ownerOf(img.Tags), cmp.Or(img.Name, path.Base(id))
	}

	return m.operation(ctx, c)
}

func (m *Mock) migOperation(ctx context.Context, project, location, name, opType string) (opdriver.Start, bool) {
	return m.operation(ctx, computeop.Change{
		Project: m.orDefault(project), Scope: computeop.ScopeOf(location), Collection: "instanceGroupManagers", Name: name, Type: opType,
	})
}

func (m *Mock) templateOperation(ctx context.Context, project, region, name, opType string) (opdriver.Start, bool) {
	return m.operation(ctx, computeop.Change{
		Project: m.orDefault(project), Scope: computeop.ScopeOf(region), Collection: "instanceTemplates", Name: name,
		TargetID: driver.GCPInstanceTemplateID(region, name), Type: opType,
	})
}

func (m *Mock) projectOperation(ctx context.Context, project, opType string) (opdriver.Start, bool) {
	project = m.orDefault(project)

	return m.operation(ctx, computeop.Change{
		Project: project, Scope: computeop.ScopeGlobal, Collection: computeop.CollectionProjects, Name: project, Type: opType,
	})
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) runInstancesOperation(ctx context.Context, _ driver.InstanceConfig, _ int, out []driver.Instance) (opdriver.Start, bool) {
	if len(out) == 0 {
		return opdriver.Start{}, false
	}

	return m.instanceOperation(ctx, out[0].ID, "insert")
}

func (m *Mock) startInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesOperation(ctx, instanceIDs, "start")
}

func (m *Mock) stopInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesOperation(ctx, instanceIDs, "stop")
}

func (m *Mock) rebootInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesOperation(ctx, instanceIDs, "reset")
}

func (m *Mock) suspendInstancesGCPOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesOperation(ctx, instanceIDs, "suspend")
}

func (m *Mock) resumeInstancesGCPOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesOperation(ctx, instanceIDs, "resume")
}

func (m *Mock) terminateInstancesOperation(ctx context.Context, instanceIDs []string) (opdriver.Start, bool) {
	return m.instancesOperation(ctx, instanceIDs, "delete")
}

func (m *Mock) removeInstanceOperation(ctx context.Context, instanceID string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "delete")
}

func (m *Mock) mutateInstanceGCPOperation(
	ctx context.Context, instanceID string, _ map[string]string, _ []string, _ string,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "update")
}

func (m *Mock) setInstanceLabelsGCPOperation(
	ctx context.Context, instanceID string, _ map[string]string, _ []string,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "update")
}

func (m *Mock) modifyInstanceOperation(ctx context.Context, instanceID string, _ driver.ModifyInstanceInput) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "update")
}

func (m *Mock) updateInstanceGCPOperation(ctx context.Context, instanceID string, _ *driver.GCPInstanceUpdate) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "update")
}

func (m *Mock) updateStoppedInstanceGCPOperation(
	ctx context.Context, instanceID string, _ string, _ *driver.GCPInstanceUpdate,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "update")
}

func (m *Mock) moveInstanceNICGCPOperation(ctx context.Context, instanceID string, _ *driver.GCPInstanceUpdate) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "updateNetworkInterface")
}

func (m *Mock) simulateMaintenanceEventGCPOperation(ctx context.Context, instanceID string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "simulateMaintenanceEvent")
}

func (m *Mock) setDiskAutoDeleteGCPOperation(ctx context.Context, _, instanceID string, _ bool) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "setDiskAutoDelete")
}

func (m *Mock) attachVolumeOperation(ctx context.Context, _, instanceID, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "attachDisk")
}

func (m *Mock) attachDiskGCPOperation(ctx context.Context, instanceID, _, _ string, _ bool) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "attachDisk")
}

func (m *Mock) detachVolumeOperation(ctx context.Context, _, instanceID, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "detachDisk")
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createVolumeOperation(ctx context.Context, _ driver.VolumeConfig, out *driver.VolumeInfo) (opdriver.Start, bool) {
	return m.diskOperation(ctx, out.ID, "insert")
}

func (m *Mock) deleteVolumeOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.diskOperation(ctx, id, "delete")
}

func (m *Mock) resizeVolumeGCPOperation(ctx context.Context, volumeID string, _ int) (opdriver.Start, bool) {
	return m.diskOperation(ctx, volumeID, "resize")
}

func (m *Mock) setVolumeLabelsGCPOperation(ctx context.Context, volumeID string, _ map[string]string, _ []string) (opdriver.Start, bool) {
	return m.diskOperation(ctx, volumeID, "setLabels")
}

func (m *Mock) createSnapshotOperation(ctx context.Context, _ driver.SnapshotConfig, out *driver.SnapshotInfo) (opdriver.Start, bool) {
	return m.snapshotOperation(ctx, out.ID, "insert")
}

func (m *Mock) deleteSnapshotOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.snapshotOperation(ctx, id, "delete")
}

func (m *Mock) setSnapshotLabelsGCPOperation(
	ctx context.Context, snapshotID string, _ map[string]string, _ []string,
) (opdriver.Start, bool) {
	return m.snapshotOperation(ctx, snapshotID, "setLabels")
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createImageOperation(ctx context.Context, _ driver.ImageConfig, out *driver.ImageInfo) (opdriver.Start, bool) {
	return m.imageOperation(ctx, out.ID, "insert")
}

func (m *Mock) deregisterImageOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.imageOperation(ctx, id, "delete")
}

func (m *Mock) setImageLabelsGCPOperation(ctx context.Context, imageID string, _ map[string]string, _ []string) (opdriver.Start, bool) {
	return m.imageOperation(ctx, imageID, "setLabels")
}

func (m *Mock) patchImageGCPOperation(ctx context.Context, imageID string, _ *driver.GCPImagePatch) (opdriver.Start, bool) {
	return m.imageOperation(ctx, imageID, "setLabels")
}

func (m *Mock) deprecateImageGCPOperation(ctx context.Context, imageID string, _ *driver.GCPImageDeprecation) (opdriver.Start, bool) {
	return m.imageOperation(ctx, imageID, "deprecate")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) createInstanceGroupManagerGCPOperation(ctx context.Context, igm driver.GCPInstanceGroupManager) (opdriver.Start, bool) {
	return m.migOperation(ctx, igm.Project, igm.Scope(), igm.Name, "insert")
}

func (m *Mock) deleteInstanceGroupManagerGCPOperation(
	ctx context.Context, project string, zone string, name string,
) (opdriver.Start, bool) {
	return m.migOperation(ctx, project, zone, name, "delete")
}

func (m *Mock) updateInstanceGroupManagerGCPOperation(
	ctx context.Context, project string, scope string, name string,
	_ func(driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error),
) (opdriver.Start, bool) {
	return m.migOperation(ctx, project, scope, name, "patch")
}

func (m *Mock) resizeInstanceGroupManagerGCPOperation(
	ctx context.Context, project string, zone string, name string, _ int,
) (opdriver.Start, bool) {
	return m.migOperation(ctx, project, zone, name, "resize")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) createInstanceTemplateGCPOperation(ctx context.Context, t driver.GCPInstanceTemplate) (opdriver.Start, bool) {
	return m.templateOperation(ctx, t.Project, t.Region, t.Name, "insert")
}

func (m *Mock) deleteInstanceTemplateGCPOperation(
	ctx context.Context, project string, region string, name string,
) (opdriver.Start, bool) {
	return m.templateOperation(ctx, project, region, name, "delete")
}

func (m *Mock) setCommonInstanceMetadataGCPOperation(
	ctx context.Context, project string, _ string, _ []driver.GCPMetadataItem,
) (opdriver.Start, bool) {
	return m.projectOperation(ctx, project, "setCommonInstanceMetadata")
}

func (m *Mock) setDefaultNetworkTierGCPOperation(ctx context.Context, project, _ string) (opdriver.Start, bool) {
	return m.projectOperation(ctx, project, "setDefaultNetworkTier")
}

func (m *Mock) setMachineTypeGCPOperation(ctx context.Context, instanceID, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "setMachineType")
}

func (m *Mock) replaceInstanceGCPOperation(
	ctx context.Context, instanceID string, _ *driver.GCPInstanceReplacement,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "update")
}

func (m *Mock) renameInstanceGCPOperation(ctx context.Context, instanceID, _, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "setName")
}

func (m *Mock) setSchedulingGCPOperation(ctx context.Context, instanceID string, _ json.RawMessage) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "setScheduling")
}

func (m *Mock) updateShieldedConfigGCPOperation(
	ctx context.Context, instanceID string, _ *driver.GCPShieldedConfig,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "updateShieldedInstanceConfig")
}

func (m *Mock) detachDeviceGCPOperation(ctx context.Context, instanceID, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "detachDisk")
}

func (m *Mock) addAccessConfigGCPOperation(ctx context.Context, instanceID string, _ *driver.GCPAccessConfig) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "addAccessConfig")
}

func (m *Mock) updateAccessConfigGCPOperation(ctx context.Context, instanceID string, _ *driver.GCPAccessConfig) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "updateAccessConfig")
}

func (m *Mock) setDeletionProtectionGCPOperation(ctx context.Context, instanceID string, _ *bool) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "setDeletionProtection")
}

func (m *Mock) deleteInterfaceAccessConfigGCPOperation(
	ctx context.Context, _, _, _, name, instanceID string,
) (opdriver.Start, bool) {
	return m.deleteAccessConfigGCPOperation(ctx, instanceID, name)
}

func (m *Mock) deleteAccessConfigGCPOperation(ctx context.Context, instanceID, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, instanceID, "deleteAccessConfig")
}
