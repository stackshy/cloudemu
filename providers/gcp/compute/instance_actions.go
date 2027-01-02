package compute

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Reasons the Compute Engine API gives with an error.
const (
	reasonRequired    = "required"
	reasonStateNotMet = "stateNotMet"
)

// editInstance changes an instance under the store lock. When edit fails it
// must have changed nothing.
func (m *Mock) editInstance(instanceID string, edit func(*instanceData) error) error {
	found, err := m.instances.Mutate(instanceID, func(p **instanceData) error { return edit(*p) })
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return err
}

func (d *instanceData) setTag(key, value string) {
	d.Tags = mergeTags(d.Tags, map[string]string{key: value}, nil)
}

func mustBeStopped(inst *instanceData, what string) error {
	if inst.State == driver.StateStopped || inst.State == driver.StateTerminated {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, reasonStateNotMet,
		"Instance %s must be stopped before %s can be changed.", inst.Tags[driver.GCPNameTag], what)
}

// SetMachineTypeGCP changes the machine type of a stopped instance.
//
//cloudemu:operation compute
func (m *Mock) SetMachineTypeGCP(ctx context.Context, instanceID, machineType string) error {
	return m.editInstance(instanceID, func(inst *instanceData) error {
		if err := mustBeStopped(inst, "the machine type"); err != nil {
			return err
		}

		if err := m.CheckMachineTypeGCP(ctx, inst.Tags[driver.GCPZoneTag], machineType); err != nil {
			return err
		}

		inst.InstanceType = lastSegment(machineType)

		return nil
	})
}

// UpdateShieldedConfigGCP sets the fields change has on a stopped instance.
//
//cloudemu:operation compute
func (m *Mock) UpdateShieldedConfigGCP(_ context.Context, instanceID string, change *driver.GCPShieldedConfig) error {
	return m.editInstance(instanceID, func(inst *instanceData) error {
		if err := mustBeStopped(inst, "its shielded instance config"); err != nil {
			return err
		}

		inst.setTag(driver.GCPShieldedTag, encodeTag(change.Over(driver.GCPShieldedConfigOf(inst.Tags))))

		return nil
	})
}

// RenameInstanceGCP renames a stopped instance.
//
//cloudemu:operation compute
func (m *Mock) RenameInstanceGCP(ctx context.Context, instanceID, current, name string) error {
	if err := driver.ValidateGCPResourceName(name); err != nil {
		return err
	}

	m.nameMu.Lock()
	defer m.nameMu.Unlock()

	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if current != inst.Tags[driver.GCPNameTag] {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'currentName': '%s'. Must match the instance's current name.", current)
	}

	release, err := m.reserveInstanceName(ctx, name, inst.Tags[driver.GCPZoneTag])
	if err != nil {
		return err
	}

	defer release()

	return m.updateStopped(instanceID, "name",
		&instanceUpdate{GCPInstanceUpdate: driver.GCPInstanceUpdate{Set: map[string]string{driver.GCPNameTag: name}}})
}

func deviceIndex(disks []driver.GCPAttachedDisk, device string) int {
	return slices.IndexFunc(disks, func(d driver.GCPAttachedDisk) bool { return d.DeviceName == device })
}

// diskOfDevice returns the disk an instance has as device, nil when no disk
// resource backs it.
func (m *Mock) diskOfDevice(ctx context.Context, instanceID, device string, missing error) (*driver.VolumeInfo, error) {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	disks := driver.GCPDisksOf(inst.Tags)

	i := deviceIndex(disks, device)
	if i < 0 {
		return nil, missing
	}

	name := lastSegment(disks[i].Source)
	if name == "" {
		name = device
	}

	vol, err := m.FindDiskGCP(ctx, name, inst.Tags[driver.GCPZoneTag])
	if err != nil {
		return nil, nil //nolint:nilerr,nilnil // the disk is only in the list of the instance
	}

	return vol, nil
}

// DetachDeviceGCP detaches the disk an instance has as device.
//
//cloudemu:operation compute
func (m *Mock) DetachDeviceGCP(ctx context.Context, instanceID, device string) error {
	if device == "" {
		return cerrors.New(cerrors.InvalidArgument, "deviceName is required")
	}

	vol, err := m.diskOfDevice(ctx, instanceID, device,
		cerrors.New(cerrors.InvalidArgument, "no attached disk with deviceName "+device))
	if err != nil {
		return err
	}

	if vol != nil {
		if err := m.DetachVolume(ctx, vol.ID, instanceID, device); err != nil {
			return err
		}
	}

	return m.editInstance(instanceID, func(inst *instanceData) error {
		kept := slices.DeleteFunc(driver.GCPDisksOf(inst.Tags), func(d driver.GCPAttachedDisk) bool { return d.DeviceName == device })
		inst.setTag(driver.GCPDisksTag, encodeTag(kept))

		return nil
	})
}

// DiskOfDeviceGCP implements driver.GCPInstanceSettings.
func (m *Mock) DiskOfDeviceGCP(ctx context.Context, instanceID, device string) (string, error) {
	if device == "" {
		return "", cerrors.NewReason(cerrors.InvalidArgument, reasonRequired, "Required field 'deviceName' not specified")
	}

	vol, err := m.diskOfDevice(ctx, instanceID, device, cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'deviceName': '%s'. No disk with this device name is attached to the instance.", device))
	if err != nil {
		return "", err
	}

	if vol == nil {
		return device, nil
	}

	return vol.ID, nil
}

// listedDevice returns the device name under which the disk list of an instance
// has the disk that DiskOfDeviceGCP calls diskID.
func (m *Mock) listedDevice(ctx context.Context, instanceID, diskID string) (string, bool) {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return "", false
	}

	disks := driver.GCPDisksOf(inst.Tags)
	for i := range disks {
		if id, err := m.DiskOfDeviceGCP(ctx, instanceID, disks[i].DeviceName); err == nil && id == diskID {
			return disks[i].DeviceName, true
		}
	}

	return "", false
}

// setListedAutoDelete sets the flag of device in the disk list of an instance.
func (m *Mock) setListedAutoDelete(instanceID, device string, autoDelete bool) error {
	return m.editInstance(instanceID, func(inst *instanceData) error {
		disks := driver.GCPDisksOf(inst.Tags)

		if i := deviceIndex(disks, device); i >= 0 {
			disks[i].AutoDelete = autoDelete
			inst.setTag(driver.GCPDisksTag, encodeTag(disks))
		}

		return nil
	})
}

// AddAccessConfigGCP gives an instance another external IP.
//
//cloudemu:operation compute
func (m *Mock) AddAccessConfigGCP(_ context.Context, instanceID string, ac *driver.GCPAccessConfig) error {
	if ac.Interface != nil {
		if err := checkInterfaceName(*ac.Interface); err != nil {
			return err
		}
	}

	return m.editInstance(instanceID, func(inst *instanceData) error {
		configs := driver.GCPAccessConfigsOf(inst.Tags)
		configs = append(configs, withAccessConfigDefaults(ac, inst.Tags[driver.GCPNameTag], len(configs)))

		if err := checkOneAccessConfig(len(configs), "networkInterface", driver.GCPInterfaceName); err != nil {
			return err
		}

		inst.setTag(driver.GCPAccessConfigsTag, encodeTag(configs))

		return nil
	})
}

// UpdateAccessConfigGCP changes the public PTR settings of an access config.
//
//cloudemu:operation compute
func (m *Mock) UpdateAccessConfigGCP(_ context.Context, instanceID string, ac *driver.GCPAccessConfig) error {
	if ac.Interface != nil {
		if err := checkInterfaceName(*ac.Interface); err != nil {
			return err
		}
	}

	name := ac.Name
	if name == "" {
		name = defaultAccessConfigName
	}

	return m.editAccessConfigs(instanceID, name, func(configs []driver.GCPAccessConfig, i int) []driver.GCPAccessConfig {
		configs[i].SetPublicPtr = ac.SetPublicPtr
		configs[i].PublicPtrDomainName = ac.PublicPtrDomainName

		return configs
	})
}

// DeleteInterfaceAccessConfigGCP implements driver.GCPAccessConfigDeletion.
//
//cloudemu:operation compute
//cloudemu:name DeleteAccessConfigGCP
func (m *Mock) DeleteInterfaceAccessConfigGCP(ctx context.Context, zone, instance, networkInterface, name string) (string, error) {
	inst, err := m.FindInstanceGCP(ctx, instance, zone)
	if err != nil {
		return "", err
	}

	if err := checkInterfaceName(networkInterface); err != nil {
		return "", err
	}

	if err := m.DeleteAccessConfigGCP(ctx, inst.ID, name); err != nil {
		return "", err
	}

	return inst.ID, nil
}

// DeleteAccessConfigGCP takes an external IP from an instance.
//
//cloudemu:operation compute
func (m *Mock) DeleteAccessConfigGCP(_ context.Context, instanceID, name string) error {
	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "accessConfig is required")
	}

	return m.editAccessConfigs(instanceID, name, func(configs []driver.GCPAccessConfig, _ int) []driver.GCPAccessConfig {
		return slices.DeleteFunc(configs, func(ac driver.GCPAccessConfig) bool { return ac.Name == name })
	})
}

// CheckNetworkInterfaceGCP implements driver.GCPResources.
func (*Mock) CheckNetworkInterfaceGCP(_ context.Context, name string) error {
	return checkInterfaceName(name)
}

// SetDeletionProtectionGCP implements driver.GCPInstanceSettings.
//
//cloudemu:operation compute
//cloudemu:name MutateInstanceGCP
func (m *Mock) SetDeletionProtectionGCP(ctx context.Context, instanceID string, enabled *bool) error {
	if enabled == nil || *enabled {
		return m.MutateInstanceGCP(ctx, instanceID, map[string]string{driver.GCPDeletionProtectionTag: tagTrue}, nil, "")
	}

	return m.MutateInstanceGCP(ctx, instanceID, nil, []string{driver.GCPDeletionProtectionTag}, "")
}

// editAccessConfigs stores what edit makes of the access configs of an
// instance, given the index of the one called name.
func (m *Mock) editAccessConfigs(
	instanceID, name string, edit func(configs []driver.GCPAccessConfig, i int) []driver.GCPAccessConfig,
) error {
	return m.editInstance(instanceID, func(inst *instanceData) error {
		configs := driver.GCPAccessConfigsOf(inst.Tags)

		i := slices.IndexFunc(configs, func(ac driver.GCPAccessConfig) bool { return ac.Name == name })
		if i < 0 {
			return cerrors.New(cerrors.InvalidArgument, "no accessConfig named "+name)
		}

		inst.setTag(driver.GCPAccessConfigsTag, encodeTag(edit(configs, i)))

		return nil
	})
}

// SetInstanceLabelsGCP writes the labels of a request (instances.setLabels).
// MutateInstanceGCP also takes the internal tags, so it cannot check these.
//
//cloudemu:operation compute
//cloudemu:name MutateInstanceGCP
func (m *Mock) SetInstanceLabelsGCP(ctx context.Context, instanceID string, set map[string]string, remove []string) error {
	if err := checkLabels(fieldLabels, set); err != nil {
		return err
	}

	return m.MutateInstanceGCP(ctx, instanceID, set, remove, "")
}
