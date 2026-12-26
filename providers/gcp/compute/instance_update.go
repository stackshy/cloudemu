package compute

import (
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.GCPAccessConfigAdder = (*Mock)(nil)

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

// AddAccessConfigGCP gives the network interface nic of an instance its access
// config, given as JSON. The check that it has none yet and the write happen under
// one store lock.
func (m *Mock) AddAccessConfigGCP(instanceID, nic string, config json.RawMessage) error {
	added, err := json.Marshal([]json.RawMessage{config})
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "access config of %s is not valid JSON", nic)
	}

	u := &InstanceUpdateGCP{Set: map[string]string{driver.GCPAccessConfigsTag: string(added)}}

	return m.updateInstance(instanceID, u, func(old *instanceData) error {
		var current []json.RawMessage
		if json.Unmarshal([]byte(old.Tags[driver.GCPAccessConfigsTag]), &current) == nil && len(current) > 0 {
			return tooManyAccessConfigs("networkInterface", nic)
		}

		return nil
	})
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
	found, err := m.instances.Mutate(instanceID, func(p **instanceData) error {
		inst := *p

		if allowed != nil {
			if err := allowed(inst); err != nil {
				return err
			}
		}

		if u.Precondition != nil {
			current := toInstance(inst)
			if !u.Precondition(&current) {
				return ErrStaleInstance
			}
		}

		inst.Tags = mergeTags(inst.Tags, u.Set, u.Remove)

		if u.MachineType != "" {
			inst.InstanceType = u.MachineType
		}

		if u.SubnetID != "" || u.ClearSubnet {
			inst.SubnetID = u.SubnetID
		}

		if u.PrivateIP != "" {
			inst.PrivateIP = u.PrivateIP
		}

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return err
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
