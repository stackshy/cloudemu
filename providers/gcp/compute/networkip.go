package compute

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// NameTag is the tag holding the instance name the Compute Engine API gave it.
const NameTag = "cloudemu:gcpName"

// SetSubnetIPs wires the networking provider that leases in-subnet IPs, so an
// instance in a subnetwork gets a free IP of its range and frees it on delete.
func (m *Mock) SetSubnetIPs(s netdriver.SubnetIPs) {
	m.subnetIPs = s
}

// leaseHolder names an instance in a subnet lease: its Compute Engine path
// when the API named it, otherwise its id.
func leaseHolder(id string, tags map[string]string) string {
	name, zone := tags[NameTag], tags[gcpZoneTagKey]
	if name == "" || zone == "" {
		return id
	}

	return "projects/" + tags[ProjectTag] + "/zones/" + zone + "/instances/" + name
}

// leaseIP leases want, or the first free IP, of subnet to holder. It returns
// "" with no error when the instance takes no subnet IP: no subnetwork, or no
// networking provider wired.
func (m *Mock) leaseIP(ctx context.Context, subnet, want, holder string) (string, error) {
	if subnet == "" || m.subnetIPs == nil {
		return "", nil
	}

	return m.subnetIPs.ReserveSubnetIP(ctx, subnet, want, holder)
}

// ipLease is a subnet IP an instance holds, under the name holder.
type ipLease struct {
	subnet, ip, holder string
}

// lease returns the subnet IP d holds; its ip is "" when d holds none.
func (d *instanceData) lease() ipLease {
	return ipLease{subnet: d.SubnetID, ip: d.LeasedIP, holder: d.LeaseHolder}
}

// release frees a lease an instance no longer holds.
func (m *Mock) release(ctx context.Context, l ipLease) {
	if l.ip != "" && m.subnetIPs != nil {
		m.subnetIPs.ReleaseSubnetIP(ctx, l.subnet, l.ip, l.holder)
	}
}

// dropLease takes the lease off the instance's record and frees it.
func (m *Mock) dropLease(ctx context.Context, instanceID string) {
	var held ipLease

	m.instances.Update(instanceID, func(inst *instanceData) *instanceData {
		held = inst.lease()
		inst.LeasedIP, inst.LeaseHolder = "", ""

		return inst
	})

	m.release(ctx, held)
}

// MoveInstanceNICGCP moves a stopped instance's interface to another
// subnetwork: it leases the new IP first, writes the record, then frees the
// lease that write replaced. A failed write leaves the instance's lease alone.
//
//cloudemu:operation compute
func (m *Mock) MoveInstanceNICGCP(ctx context.Context, instanceID string, u *InstanceUpdateGCP) error {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	taken := ipLease{subnet: u.SubnetID, holder: leaseHolder(inst.ID, inst.Tags)}

	var err error
	if taken.ip, err = m.leaseIP(ctx, taken.subnet, u.PrivateIP, taken.holder); err != nil {
		return err
	}

	moved := *u
	moved.lease = &taken

	if taken.ip != "" {
		moved.PrivateIP = taken.ip
	}

	if err := m.UpdateStoppedInstanceGCP(ctx, instanceID, "network", &moved); err != nil {
		// The instance may hold this very lease: it had the IP before, or
		// another move to the same IP won.
		if cur, ok := m.instances.Get(instanceID); !ok || cur.lease() != taken {
			m.release(ctx, taken)
		}

		return err
	}

	if moved.replaced != taken {
		m.release(ctx, moved.replaced)
	}

	return nil
}
