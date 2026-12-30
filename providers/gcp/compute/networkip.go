package compute

import (
	"cmp"
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// leaseHolder names an instance in a subnet lease: its Compute Engine path
// when the API named it, otherwise its id.
func leaseHolder(id string, tags map[string]string) string {
	name, zone := tags[driver.GCPNameTag], tags[gcpZoneTagKey]
	if name == "" || zone == "" {
		return id
	}

	return "projects/" + tags[ProjectTag] + "/zones/" + zone + "/instances/" + name
}

// leaseIP leases want, or the first free IP, of subnet to holder. It returns
// "" with no error when the instance takes no subnet IP: no subnetwork, or no
// networking provider wired.
func (m *Mock) leaseIP(ctx context.Context, subnet, want, holder string) (string, error) {
	if subnet == "" || m.network == nil {
		return "", nil
	}

	return m.network.ReserveSubnetIP(ctx, subnet, want, holder)
}

// HoldsSubnetIP reports whether an instance leases a subnet IP as holder.
func (m *Mock) HoldsSubnetIP(holder string) bool {
	return m.instances.Any(func(_ string, inst *instanceData) bool { return inst.LeasedIP != "" && inst.LeaseHolder == holder })
}

// ipLease is a subnet IP an instance holds, under the name holder.
type ipLease struct {
	subnet, ip, holder string
}

// lease returns the subnet IP d holds; its ip is "" when d holds none.
func (d *instanceData) lease() ipLease {
	return ipLease{subnet: d.SubnetworkID, ip: d.LeasedIP, holder: d.LeaseHolder}
}

// release frees a lease an instance no longer holds.
func (m *Mock) release(ctx context.Context, l ipLease) {
	if l.ip != "" && m.network != nil {
		m.network.ReleaseSubnetIP(ctx, l.subnet, l.ip, l.holder)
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
func (m *Mock) MoveInstanceNICGCP(ctx context.Context, instanceID string, u *driver.GCPInstanceUpdate) error {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if err := checkInterface(inst, u.Interface); err != nil {
		return err
	}

	to, err := m.resolveMove(ctx, inst, u)
	if err != nil {
		return err
	}

	taken := ipLease{subnet: to.SubnetworkID, holder: leaseHolder(inst.ID, inst.Tags)}

	if taken.ip, err = m.leaseIP(ctx, taken.subnet, to.IP, taken.holder); err != nil {
		return err
	}

	moved := instanceUpdate{GCPInstanceUpdate: *u}
	moved.member, moved.PrivateIP = to, to.IP
	moved.lease = &taken

	if taken.ip != "" {
		moved.PrivateIP = taken.ip
	}

	if err := m.updateStopped(instanceID, "network", &moved); err != nil {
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

// SetNetworkLookup wires the networking provider: it resolves the network and
// subnetwork of an instance and leases the instance's IP.
func (m *Mock) SetNetworkLookup(n netdriver.GCPNetworkLookup) {
	m.network = n
}

// resolveNetwork checks the network, subnetwork and IP an instance asks for.
// Without a networking provider they are taken as given.
func (m *Mock) resolveNetwork(ctx context.Context, tags map[string]string, network, subnet, ip string) (*netdriver.GCPMembership, error) {
	if m.network == nil {
		return &netdriver.GCPMembership{NetworkID: network, SubnetworkID: subnet, IP: ip}, nil
	}

	return m.network.ResolveGCPInterface(ctx, &netdriver.GCPInterface{
		Region: m.regionOf(tags), Network: network, Subnetwork: subnet, IP: ip,
	})
}

// regionOf is the region of an instance's zone, or the provider's when the
// instance has none.
func (m *Mock) regionOf(tags map[string]string) string {
	zone := tags[gcpZoneTagKey]
	if i := strings.LastIndex(zone, "-"); i > 0 {
		return zone[:i]
	}

	return m.opts.Region
}

// resolveMove fills in the network and subnetwork an interface moves to. The
// part u leaves out follows from the other; with neither the interface stays.
func (m *Mock) resolveMove(ctx context.Context, inst *instanceData, u *driver.GCPInstanceUpdate) (*netdriver.GCPMembership, error) {
	network, subnet := u.NetworkID, u.SubnetworkID
	if network == "" && subnet == "" {
		network, subnet = inst.NetworkID, inst.SubnetID
	}

	to, err := m.resolveNetwork(ctx, inst.Tags, network, subnet, u.PrivateIP)
	required := cerrors.ReasonOf(err) == netdriver.ReasonGCPSubnetworkRequired

	if err != nil && !required {
		return nil, err
	}

	if required || (m.network != nil && u.NetworkID != "" && to.SubnetworkID == "") {
		return nil, cerrors.New(cerrors.InvalidArgument, "Required field 'resource.subnetwork' not specified")
	}

	return to, nil
}

// setNetwork stores what cfg says about the instance's place in the network.
func (d *instanceData) setNetwork(cfg *driver.InstanceConfig, at *netdriver.GCPMembership) {
	d.VPCID, d.NetworkID, d.SubnetworkID = at.VPCID, at.NetworkID, at.SubnetworkID
	d.SubnetID = cmp.Or(cfg.SubnetID, at.SubnetworkID)
	d.NetworkTags = slices.Clone(cfg.NetworkTags)
	d.ServiceAccounts = slices.Clone(cfg.ServiceAccounts)
	d.ServiceAccountScopes = slices.Clone(cfg.ServiceAccountScopes)
}
