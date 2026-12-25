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

// releaseIP frees the subnet IP an instance leased, if any.
func (m *Mock) releaseIP(ctx context.Context, inst *instanceData) {
	if inst.LeasedIP == "" || m.subnetIPs == nil {
		return
	}

	m.subnetIPs.ReleaseSubnetIP(ctx, inst.SubnetID, inst.LeasedIP, inst.LeaseHolder)
}

// MoveInstanceNICGCP moves a stopped instance's interface to another
// subnetwork: it leases the new IP first, writes the record, then frees the old
// IP, so a failed write leaves the old lease in place.
func (m *Mock) MoveInstanceNICGCP(ctx context.Context, instanceID string, u *InstanceUpdateGCP) error {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	old := *inst
	holder := leaseHolder(old.ID, old.Tags)

	ip, err := m.leaseIP(ctx, u.SubnetID, u.PrivateIP, holder)
	if err != nil {
		return err
	}

	moved := *u
	moved.leasedIP, moved.leaseHolder, moved.setLease = ip, holder, true

	if ip != "" {
		moved.PrivateIP = ip
	}

	// A move that keeps the same lease must not free it either way.
	same := old.LeasedIP == ip && old.SubnetID == u.SubnetID

	if err := m.UpdateStoppedInstanceGCP(instanceID, "network", &moved); err != nil {
		if ip != "" && !same {
			m.subnetIPs.ReleaseSubnetIP(ctx, u.SubnetID, ip, holder)
		}

		return err
	}

	if !same {
		m.releaseIP(ctx, &old)
	}

	return nil
}
