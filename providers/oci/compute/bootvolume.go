package compute

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// checkBootVolumeSize rejects a boot volume size outside OCI's bounds.
func checkBootVolumeSize(size int) error {
	if size < minVolumeSizeGBs || size > maxVolumeSizeGBs {
		return cerrors.Newf(cerrors.InvalidArgument,
			"boot volume size %d GBs is outside %d-%d GBs", size, minVolumeSizeGBs, maxVolumeSizeGBs)
	}

	return nil
}

// newBootVolume stores the volume an instance boots from, in the instance's
// compartment. The caller holds m.mu.
func (m *Mock) newBootVolume(instanceID, ad, imageID, displayName string, sizeInGBs int) string {
	id := m.newOCID(typeBootVolume)
	bv := &driver.OCIBootVolume{
		ID:                 id,
		AvailabilityDomain: ad,
		DisplayName:        bootVolumeName(displayName),
		SizeInGBs:          sizeInGBs,
		VpusPerGB:          defaultVpusPerGB,
		ImageID:            imageID,
		SourceDetails:      driver.OCISourceDetails{SourceType: sourceImage, ID: imageID},
		LifecycleState:     StateAvailable,
		IsHydrated:         true,
		TimeCreated:        m.now(),
		Tags:               map[string]string{},
	}

	m.bootVolumes.Set(id, bv)
	m.record(id, m.compartmentLocked(instanceID))

	return id
}

// attachBootVolume ties a boot volume to the instance booting from it. The
// caller holds m.mu.
func (m *Mock) attachBootVolume(instanceID, bootVolumeID, ad, displayName string) *driver.OCIBootVolumeAttachment {
	id := m.newOCID(typeBootVolumeAttachment)
	a := &driver.OCIBootVolumeAttachment{
		ID:                 id,
		InstanceID:         instanceID,
		BootVolumeID:       bootVolumeID,
		AvailabilityDomain: ad,
		DisplayName:        displayName,
		LifecycleState:     StateAttached,
		TimeCreated:        m.now(),
	}

	m.bootAttach.Set(id, a)
	m.record(id, m.compartmentLocked(instanceID))

	return a
}

// addVNICAttachment records the attachment holding the VNIC the VCN service
// created for an instance. The caller holds m.mu.
//
//nolint:gocritic // hugeParam: placement is the value type being recorded.
func (m *Mock) addVNICAttachment(instanceID string, at placement, displayName string, nicIndex int) *driver.OCIVNICAttachment {
	id := at.AttachmentID
	if id == "" {
		id = m.newOCID(typeVNICAttachment)
	}

	// The attachment lives in its instance's availability domain.
	ad := m.defaultAD()
	if inst, ok := m.instances.Get(instanceID); ok && inst.AD != "" {
		ad = inst.AD
	}

	a := &driver.OCIVNICAttachment{
		ID:                 id,
		InstanceID:         instanceID,
		VNICID:             at.VNICID,
		SubnetID:           at.SubnetID,
		AvailabilityDomain: ad,
		DisplayName:        displayName,
		NICIndex:           nicIndex,
		LifecycleState:     StateAttached,
		TimeCreated:        m.now(),
	}

	m.vnicAttach.Set(id, a)
	m.record(id, m.compartmentLocked(instanceID))

	return a
}

// CreateBootVolume creates a standalone boot volume, cloned from another boot
// volume or restored from a backup.
//
//cloudemu:operation workrequest
//nolint:gocritic // hugeParam: OCIBootVolume is the value type being stored.
func (m *Mock) CreateBootVolume(ctx context.Context, spec driver.OCIBootVolume) (*driver.OCIBootVolume, error) {
	if err := ocierr.CheckCompartment(ctx); err != nil {
		return nil, err
	}

	if spec.SourceDetails.SourceType == "" {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"sourceDetails is required: a boot volume is cloned from one or restored from a backup")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.validateBootSource(spec.SourceDetails); err != nil {
		return nil, err
	}

	id := m.newOCID(typeBootVolume)
	bv := spec
	bv.ID = id
	bv.LifecycleState = StateAvailable
	bv.IsHydrated = true
	bv.TimeCreated = m.now()
	bv.Tags = copyTags(spec.Tags)

	if bv.AvailabilityDomain == "" {
		bv.AvailabilityDomain = m.defaultAD()
	}

	if bv.SizeInGBs == 0 {
		bv.SizeInGBs = defaultBootVolumeGBs
	}

	if err := checkBootVolumeSize(bv.SizeInGBs); err != nil {
		return nil, err
	}

	if bv.VpusPerGB == 0 {
		bv.VpusPerGB = defaultVpusPerGB
	}

	m.bootVolumes.Set(id, &bv)
	m.record(id, m.callCompartment(ctx))

	return bv.Clone(), nil
}

// validateBootSource checks a boot volume's source exists. The caller holds m.mu.
func (m *Mock) validateBootSource(source driver.OCISourceDetails) error {
	switch source.SourceType {
	case "":
		return nil
	case sourceBootVolume:
		if !m.bootVolumes.Has(source.ID) {
			return notFoundf("boot volume %q not found", source.ID)
		}
	case sourceBootVolumeBackup, sourceVolumeBackup:
		if !m.backups.Has(source.ID) {
			return notFoundf("boot volume backup %q not found", source.ID)
		}
	case sourceImage:
		if !m.images.Has(source.ID) {
			return notFoundf("image %q not found", source.ID)
		}
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported boot volume source type %q", source.SourceType)
	}

	return nil
}

// GetBootVolume returns one boot volume.
func (m *Mock) GetBootVolume(_ context.Context, id string) (*driver.OCIBootVolume, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bv, ok := m.bootVolumes.Get(id)
	if !ok {
		return nil, bootVolumeNotFound(id)
	}

	return bv.Clone(), nil
}

// ListBootVolumes returns the boot volumes in a compartment.
func (m *Mock) ListBootVolumes(_ context.Context, compartmentID string) ([]driver.OCIBootVolume, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return listScoped(m, m.bootVolumes, compartmentID,
		func(bv *driver.OCIBootVolume) string { return bv.ID }, nil), nil
}

// UpdateBootVolume changes a boot volume's display name, size and tags.
func (m *Mock) UpdateBootVolume(_ context.Context, id string, upd driver.OCIUpdate, sizeInGBs, vpusPerGB int) (
	*driver.OCIBootVolume, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	bv, ok := m.bootVolumes.Get(id)
	if !ok {
		return nil, bootVolumeNotFound(id)
	}

	if sizeInGBs != 0 && sizeInGBs < bv.SizeInGBs {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"boot volume %q cannot shrink from %d to %d GBs", id, bv.SizeInGBs, sizeInGBs)
	}

	if sizeInGBs != 0 {
		if err := checkBootVolumeSize(sizeInGBs); err != nil {
			return nil, err
		}
	}

	var out *driver.OCIBootVolume

	m.bootVolumes.Update(id, func(v *driver.OCIBootVolume) *driver.OCIBootVolume {
		if upd.DisplayName != nil {
			v.DisplayName = *upd.DisplayName
		}

		if upd.Tags != nil {
			v.Tags = replaceTags(v.Tags, upd.Tags)
		}

		if sizeInGBs != 0 {
			v.SizeInGBs = sizeInGBs
		}

		if vpusPerGB != 0 {
			v.VpusPerGB = vpusPerGB
		}

		out = v.Clone()

		return v
	})

	return out, nil
}

// DeleteBootVolume deletes a boot volume, refusing while an instance is
// attached to it.
//
//cloudemu:operation workrequest
func (m *Mock) DeleteBootVolume(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.bootVolumes.Has(id) {
		return bootVolumeNotFound(id)
	}

	for _, a := range m.bootAttach.All() {
		if a.BootVolumeID == id {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"boot volume %q is still attached to instance %q", id, a.InstanceID)
		}
	}

	m.bootVolumes.Delete(id)
	m.forget(id)

	return nil
}

// ListBootVolumeAttachments returns the boot volume attachments in a
// compartment, narrowed to an instance or a boot volume when either is named.
func (m *Mock) ListBootVolumeAttachments(_ context.Context, compartmentID, instanceID, bootVolumeID string) (
	[]driver.OCIBootVolumeAttachment, error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return listScoped(m, m.bootAttach, compartmentID,
		func(a *driver.OCIBootVolumeAttachment) string { return a.ID },
		func(a *driver.OCIBootVolumeAttachment) bool {
			return matchesBoth(instanceID, a.InstanceID, bootVolumeID, a.BootVolumeID)
		}), nil
}

// GetBootVolumeAttachment returns one boot volume attachment.
func (m *Mock) GetBootVolumeAttachment(_ context.Context, id string) (*driver.OCIBootVolumeAttachment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, ok := m.bootAttach.Get(id)
	if !ok {
		return nil, notFoundf("boot volume attachment %q not found", id)
	}

	return a.Clone(), nil
}

// AttachBootVolume attaches a boot volume to a stopped instance.
//
//cloudemu:operation workrequest
func (m *Mock) AttachBootVolume(_ context.Context, instanceID, bootVolumeID, displayName string) (
	*driver.OCIBootVolumeAttachment, error,
) {
	if instanceID == "" || bootVolumeID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "instanceId and bootVolumeId are required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return nil, instanceNotFound(instanceID)
	}

	if inst.State != driver.StateStopped {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"instance %q must be stopped to attach a boot volume", instanceID)
	}

	if !m.bootVolumes.Has(bootVolumeID) {
		return nil, bootVolumeNotFound(bootVolumeID)
	}

	for _, a := range m.bootAttach.All() {
		if a.InstanceID == instanceID {
			return nil, cerrors.Newf(cerrors.AlreadyExists,
				"instance %q already has boot volume %q attached", instanceID, a.BootVolumeID)
		}

		if a.BootVolumeID == bootVolumeID {
			return nil, cerrors.Newf(cerrors.AlreadyExists,
				"boot volume %q is already attached to instance %q", bootVolumeID, a.InstanceID)
		}
	}

	return m.attachBootVolume(instanceID, bootVolumeID, inst.AD, displayName).Clone(), nil
}

// DetachBootVolume detaches a boot volume attachment.
//
//cloudemu:operation workrequest
func (m *Mock) DetachBootVolume(_ context.Context, attachmentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.bootAttach.Get(attachmentID)
	if !ok {
		return notFoundf("boot volume attachment %q not found", attachmentID)
	}

	if inst, ok := m.instances.Get(a.InstanceID); ok && inst.State != driver.StateStopped {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"instance %q must be stopped to detach its boot volume", a.InstanceID)
	}

	m.bootAttach.Delete(attachmentID)
	m.forget(attachmentID)

	return nil
}

// ListVNICAttachments returns the VNIC attachments in a compartment, narrowed
// to an instance or a VNIC when either is named.
func (m *Mock) ListVNICAttachments(_ context.Context, compartmentID, instanceID, vnicID string) (
	[]driver.OCIVNICAttachment, error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return listScoped(m, m.vnicAttach, compartmentID,
		func(a *driver.OCIVNICAttachment) string { return a.ID },
		func(a *driver.OCIVNICAttachment) bool {
			return matchesBoth(instanceID, a.InstanceID, vnicID, a.VNICID)
		}), nil
}

// GetVNICAttachment returns one VNIC attachment.
func (m *Mock) GetVNICAttachment(_ context.Context, id string) (*driver.OCIVNICAttachment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, ok := m.vnicAttach.Get(id)
	if !ok {
		return nil, notFoundf("VNIC attachment %q not found", id)
	}

	return a.Clone(), nil
}

// AttachVNIC adds a secondary VNIC to an instance, creating it in the VCN
// service and recording the attachment.
//
//cloudemu:operation workrequest
func (m *Mock) AttachVNIC(ctx context.Context, instanceID, subnetID, displayName, hostname string, nsgIDs []string) (
	*driver.OCIVNICAttachment, error,
) {
	if instanceID == "" || subnetID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "instanceId and createVnicDetails.subnetId are required")
	}

	net := m.networking()
	if net == nil {
		return nil, cerrors.New(cerrors.Unimplemented, "no VCN service is wired; a VNIC cannot be created")
	}

	if _, err := m.instanceAD(instanceID); err != nil {
		return nil, err
	}

	at, err := m.place(ctx, net, subnetID, displayName, hostname, nsgIDs, nil)
	if err != nil {
		return nil, err
	}

	out, err := m.recordVNICAttachment(instanceID, at, displayName)
	if err != nil {
		// A terminate won the race, so the VNIC just created has no instance.
		unplace(ctx, net, at.VNICID)

		return nil, err
	}

	return out, nil
}

// recordVNICAttachment ties a freshly placed VNIC to its instance, if the
// instance still exists.
//
//nolint:gocritic // hugeParam: placement is the value type being recorded.
func (m *Mock) recordVNICAttachment(instanceID string, at placement, displayName string) (*driver.OCIVNICAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.instances.Has(instanceID) {
		return nil, instanceNotFound(instanceID)
	}

	return m.addVNICAttachment(instanceID, at, displayName, m.nextNICIndex(instanceID)).Clone(), nil
}

// DetachVNIC detaches a secondary VNIC and deletes it. The primary VNIC only
// goes away with the instance, as it does in real OCI.
//
//cloudemu:operation workrequest
func (m *Mock) DetachVNIC(ctx context.Context, attachmentID string) error {
	vnicID, err := m.removeVNICAttachment(attachmentID)
	if err != nil {
		return err
	}

	unplace(ctx, m.networking(), vnicID)

	return nil
}

func (m *Mock) removeVNICAttachment(attachmentID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.vnicAttach.Get(attachmentID)
	if !ok {
		return "", notFoundf("VNIC attachment %q not found", attachmentID)
	}

	d, ok := m.details.Get(a.InstanceID)
	if ok && d.VNICID == a.VNICID {
		return "", cerrors.Newf(cerrors.FailedPrecondition,
			"VNIC attachment %q is primary; it is detached with the instance", attachmentID)
	}

	m.vnicAttach.Delete(attachmentID)
	m.forget(attachmentID)

	return a.VNICID, nil
}

// nextNICIndex is the position a new VNIC takes on an instance. The caller
// holds m.mu.
func (m *Mock) nextNICIndex(instanceID string) int {
	n := 0

	for _, a := range m.vnicAttach.All() {
		if a.InstanceID == instanceID {
			n++
		}
	}

	return n
}

// instanceAD returns an instance's availability domain, or a not-found error.
func (m *Mock) instanceAD(instanceID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return "", instanceNotFound(instanceID)
	}

	return inst.AD, nil
}

func bootVolumeNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "boot volume %q not found", id)
}

// bootVolumeName is what OCI calls an instance's boot volume when the caller
// named the instance.
func bootVolumeName(instanceName string) string {
	if instanceName == "" {
		return ""
	}

	return instanceName + " (Boot Volume)"
}
