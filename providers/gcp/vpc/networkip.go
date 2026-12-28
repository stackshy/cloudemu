package vpc

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var _ driver.GCPNetworkLookup = (*Mock)(nil)

const fieldInstanceSubnetwork = "resource.networkInterfaces[0].subnetwork"

// ResolveGCPInterface finds the network and subnetwork an instance attaches to.
// With only a network it is the network's own subnetwork in the region, with
// only a subnetwork that one's network, and with neither the default network.
// A custom mode network needs the subnetwork.
// https://cloud.google.com/compute/docs/reference/rest/v1/instances/insert
//
//cloudemu:nointercept a lookup for the instance call that needs it
func (m *Mock) ResolveGCPInterface(ctx context.Context, nic *driver.GCPInterface) (*driver.GCPMembership, error) {
	project := m.project(ctx)

	sub, err := m.interfaceSubnet(ctx, nic)
	if err != nil {
		return nil, err
	}

	var v *vpcData

	if sub != nil && nic.Network == "" {
		v, _ = m.vpcs.Get(sub.VPCID)
	} else if v, err = m.interfaceNetwork(project, nic.Network); err != nil {
		return nil, err
	}

	out := &driver.GCPMembership{}
	if v != nil {
		out.VPCID, out.NetworkID = v.ID, m.networkRefOf(v)
	}

	switch {
	case sub == nil && customMode(v):
		return nil, cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonGCPSubnetworkRequired,
			"Invalid value for field 'resource.networkInterfaces[0]': '%s'. "+
				"Subnetwork should be specified for custom subnetmode network", out.NetworkID)
	case sub == nil:
		sub = m.regionSubnet(v, nic.Region)
	case sub.VPCID != out.VPCID:
		return nil, invalidField(fieldInstanceSubnetwork, nic.Subnetwork, "The subnetwork does not belong to the network.")
	}

	if sub != nil {
		out.SubnetworkID = m.subnetPath(sub)
	}

	if nic.IP != "" {
		out.IP, err = driver.ResolveGCPAddressIP(ctx, m, project, nic.Region, "resource.networkInterfaces[0].networkIP", nic.IP)
	}

	return out, err
}

// interfaceSubnet returns the subnetwork nic names, or nil when it names none.
// A bare name is looked up in the region of the interface.
func (m *Mock) interfaceSubnet(ctx context.Context, nic *driver.GCPInterface) (*subnetData, error) {
	ref := nic.Subnetwork
	if ref == "" {
		return nil, nil //nolint:nilnil // the interface names no subnetwork
	}

	if s, ok := m.subnets.Get(ref); ok {
		return s, nil
	}

	if !strings.Contains(ref, "/") {
		ref = "regions/" + nic.Region + "/subnetworks/" + ref
	}

	if key, ok := parseRef(relativeRef(ref, "", "", "")); ok && key.Scope != nic.Region {
		return nil, invalidField(fieldInstanceSubnetwork, nic.Subnetwork, "The subnetwork must be in the instance's region.")
	}

	id, path, err := m.subnetByRef(ctx, ref)
	if err != nil {
		return nil, err
	}

	s, ok := m.subnets.Get(id)
	if !ok {
		return nil, subnetNotFound(path)
	}

	return s, nil
}

// interfaceNetwork returns the network ref names, by default the network
// "default". A Shared VPC reference names its host project.
func (m *Mock) interfaceNetwork(project, ref string) (*vpcData, error) {
	if v, ok := m.vpcs.Get(ref); ok {
		return v, nil
	}

	if ref == "" {
		ref = driver.GCPDefaultNetwork
	}

	path := relativeRef(ref, project, driver.GCPScopeGlobal, collNetworks)

	if key, ok := parseRef(path); ok && key.Collection == collNetworks {
		if v, found := m.findNetwork(key.Project, key.Name); found {
			return v, nil
		}
	}

	return nil, subnetNotFound(path)
}

// customMode reports whether v is a network of the Compute Engine API without
// auto mode. One the portable API made has no mode.
func customMode(v *vpcData) bool {
	return v.Tags[NetworkNameTag] != "" && v.Tags[driver.GCPAutoModeTag] != tagTrue
}

// regionSubnet is the subnetwork of v in region that an auto mode network has:
// the one named after the network. It is nil when there is none.
func (m *Mock) regionSubnet(v *vpcData, region string) *subnetData {
	name := v.Tags[NetworkNameTag]
	if name == "" {
		return nil
	}

	for _, s := range m.subnets.All() {
		if s.VPCID == v.ID && s.AvailabilityZone == region && s.Tags[subnetNameTag] == name {
			return s
		}
	}

	return nil
}

// networkRefOf is the relative path of a network, or its driver id when the GCP
// API did not name it.
func (m *Mock) networkRefOf(v *vpcData) string {
	if v.Tags[NetworkNameTag] == "" {
		return v.ID
	}

	return m.networkPathOf(v.ID)
}
