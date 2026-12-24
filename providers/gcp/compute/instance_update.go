package compute

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// InstanceUpdateGCP is a change to the parts of an instance that live on the
// record. Set entries are merged into the tag map and Remove keys deleted; an
// empty MachineType or SubnetID keeps the current value.
type InstanceUpdateGCP struct {
	Set         map[string]string
	Remove      []string
	MachineType string
	SubnetID    string
	PrivateIP   string
	// ClearSubnet detaches the interface from its subnetwork.
	ClearSubnet bool
	// Precondition, when set, is checked against the stored instance under the
	// write lock; false refuses the change as a stale read.
	Precondition func(*driver.Instance) bool
}

// ErrStaleInstance reports that an instance changed since the caller read it.
var ErrStaleInstance = cerrors.New(cerrors.FailedPrecondition, "Supplied fingerprint does not match current fingerprint.")

// UpdateInstanceGCP applies a change that is allowed in any state.
func (m *Mock) UpdateInstanceGCP(instanceID string, u *InstanceUpdateGCP) error {
	return m.updateInstance(instanceID, u, nil)
}

// UpdateStoppedInstanceGCP applies a change GCE only allows on a TERMINATED
// instance (machine type, service account, CPU platform, name, network). The
// state check and the write happen under one store lock, so a concurrent start
// cannot slip between them. what names the refused change in the error.
func (m *Mock) UpdateStoppedInstanceGCP(instanceID, what string, u *InstanceUpdateGCP) error {
	return m.updateInstance(instanceID, u, func(old *instanceData) error {
		if old.State != compute.StateStopped && old.State != compute.StateTerminated {
			return cerrors.Newf(cerrors.FailedPrecondition, "The instance must be stopped before its %s can be changed.", what)
		}

		return nil
	})
}

// updateInstance writes u under the store lock once allowed accepts the record.
func (m *Mock) updateInstance(instanceID string, u *InstanceUpdateGCP, allowed func(*instanceData) error) error {
	var opErr error

	found := m.instances.Update(instanceID, func(old *instanceData) *instanceData {
		if allowed != nil {
			if opErr = allowed(old); opErr != nil {
				return old
			}
		}

		if u.Precondition != nil {
			current := toInstance(old)
			if !u.Precondition(&current) {
				opErr = ErrStaleInstance
				return old
			}
		}

		clone := *old
		clone.Tags = mergeTags(clone.Tags, u.Set, u.Remove)

		if u.MachineType != "" {
			clone.InstanceType = u.MachineType
		}

		if u.SubnetID != "" || u.ClearSubnet {
			clone.SubnetID = u.SubnetID
		}

		if u.PrivateIP != "" {
			clone.PrivateIP = u.PrivateIP
		}

		return &clone
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return opErr
}

// SimulateMaintenanceEventGCP checks that a host maintenance event can be
// simulated: the instance must be running. The emulator has no host, so the
// instance is unchanged.
func (m *Mock) SimulateMaintenanceEventGCP(instanceID string) error {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if inst.State != compute.StateRunning {
		return cerrors.New(cerrors.FailedPrecondition, "The instance must be running to simulate a maintenance event.")
	}

	return nil
}
