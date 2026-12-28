package compute

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// InstanceUpdateGCP is a change to the parts of an instance that live on the
// record. Set entries are merged into the tag map and Remove keys deleted; an
// empty MachineType and nil NetworkTags or ServiceAccount keep the current value.
type InstanceUpdateGCP struct {
	Set         map[string]string
	Remove      []string
	MachineType string
	// NetworkTags replaces the network tags.
	NetworkTags *[]string
	// ServiceAccount replaces the service account; one with no email detaches it.
	ServiceAccount *ServiceAccountGCP
	// NetworkID, SubnetworkID and PrivateIP are where MoveInstanceNICGCP moves
	// the interface.
	NetworkID    string
	SubnetworkID string
	PrivateIP    string
	// Precondition, when set, is checked against the stored instance under the
	// write lock; false refuses the change as a stale read.
	Precondition func(*driver.Instance) bool

	// member is where a NIC move ends.
	member *netdriver.GCPMembership
	// lease is the subnet IP a NIC move took. The write puts it on the record and
	// sets replaced to the one it found there (see MoveInstanceNICGCP).
	lease    *ipLease
	replaced ipLease
}

// ServiceAccountGCP is the service account of an instance and its OAuth scopes.
type ServiceAccountGCP struct {
	Email  string
	Scopes []string
}

// ErrStaleInstance reports that an instance changed since the caller read it.
var ErrStaleInstance = cerrors.NewReason(cerrors.FailedPrecondition, netdriver.GCPReasonConditionNotMet,
	"Supplied fingerprint does not match current fingerprint.")

// UpdateInstanceGCP applies a change that is allowed in any state.
//
//cloudemu:operation compute
func (m *Mock) UpdateInstanceGCP(_ context.Context, instanceID string, u *InstanceUpdateGCP) error {
	return m.updateInstance(instanceID, u, nil)
}

// UpdateStoppedInstanceGCP applies a change GCE only allows on a TERMINATED
// instance (machine type, service account, CPU platform, name, network). The
// state check and the write happen under one store lock, so a concurrent start
// cannot slip between them. what names the refused change in the error.
//
//cloudemu:operation compute
func (m *Mock) UpdateStoppedInstanceGCP(_ context.Context, instanceID, what string, u *InstanceUpdateGCP) error {
	return m.updateInstance(instanceID, u, func(old *instanceData) error {
		if old.State != driver.StateStopped && old.State != driver.StateTerminated {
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

		if u.lease != nil {
			u.replaced = inst.lease()
			inst.LeasedIP, inst.LeaseHolder = u.lease.ip, u.lease.holder
		}

		if u.member != nil {
			inst.VPCID, inst.NetworkID = u.member.VPCID, u.member.NetworkID
			inst.SubnetworkID, inst.SubnetID = u.member.SubnetworkID, u.member.SubnetworkID
		}

		if u.NetworkTags != nil {
			inst.NetworkTags = slices.Clone(*u.NetworkTags)
		}

		if u.ServiceAccount != nil {
			inst.setServiceAccount(u.ServiceAccount)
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

func (d *instanceData) setServiceAccount(a *ServiceAccountGCP) {
	d.ServiceAccounts, d.ServiceAccountScopes = nil, nil
	if a.Email != "" {
		d.ServiceAccounts, d.ServiceAccountScopes = []string{a.Email}, slices.Clone(a.Scopes)
	}
}

// SimulateMaintenanceEventGCP checks that a host maintenance event can be
// simulated: the instance must be running. The emulator has no host, so the
// instance is unchanged.
//
//cloudemu:operation compute
func (m *Mock) SimulateMaintenanceEventGCP(_ context.Context, instanceID string) error {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if inst.State != driver.StateRunning {
		return cerrors.New(cerrors.FailedPrecondition, "The instance must be running to simulate a maintenance event.")
	}

	return nil
}
