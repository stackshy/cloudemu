package vnet

import (
	"context"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var _ driver.AzureSubnetRules = (*Mock)(nil)

const (
	typeVirtualNetworks = "virtualNetworks"
	typeSubnets         = "subnets"

	armSubnetNATTag = "cloudemu:azureSubnetNATGateway"
)

// The checks below read one store and the delete after them writes another, so
// a resource that takes a reference in the same moment can slip through. Azure
// has that window too.

// checkVNetUnused refuses a virtual network with a subnet an interface uses.
func (m *Mock) checkVNetUnused(vnetID string) error {
	vnet, ok := m.vpcs.Get(vnetID)
	if !ok || vnet.Tags[armVNetNameTag] == "" {
		return nil
	}

	name := vnet.Tags[armVNetNameTag]

	for _, nic := range m.nics.SortedValues() {
		for i := range nic.IPConfigs {
			if ref, ok := driver.ParseAzureResourceID(nic.IPConfigs[i].SubnetID); ok && ref.Type == typeVirtualNetworks && ref.Name == name {
				return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodeInUseSubnetCannotBeDeleted,
					"virtual network %s has a subnet in use by a network interface", name)
			}
		}
	}

	return nil
}

// CheckSubnetUnused refuses a subnet that a network interface still uses.
func (m *Mock) CheckSubnetUnused(ctx context.Context, subnetID string) error {
	subnet, ok := m.subnets.Get(subnetID)
	if !ok || subnet.Tags[armSubnetNameTag] == "" {
		return nil
	}

	name := subnet.Tags[armSubnetNameTag]

	for _, nic := range m.nics.SortedValues() {
		for i := range nic.IPConfigs {
			if !m.namesSubnet(nic.IPConfigs[i].SubnetID, subnet) {
				continue
			}

			id := containers.ChildID(m.resourceID(ctx, nic.ResourceGroup, "networkInterfaces", nic.Name),
				"ipConfigurations", nic.IPConfigs[i].Name)

			return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodeInUseSubnetCannotBeDeleted,
				"Subnet %s is in use by %s and cannot be deleted. In order to delete the subnet, "+
					"delete all the resources within the subnet. See aka.ms/deletesubnet.", name, id)
		}
	}

	return nil
}

// namesSubnet reports whether an ARM subnet id names the subnet.
func (m *Mock) namesSubnet(armID string, subnet *subnetData) bool {
	ref, ok := driver.ParseAzureResourceID(armID)
	if !ok || ref.Type != typeVirtualNetworks || ref.Child != typeSubnets || ref.ChildName != subnet.Tags[armSubnetNameTag] {
		return false
	}

	for _, vnet := range m.vpcs.SortedValues() {
		if vnet.Tags[armVNetNameTag] == ref.Name {
			return vnet.ID == subnet.VPCID
		}
	}

	return false
}

// inUseMessage tells what still uses the resource id.
func inUseMessage(kind, id string, refs []string) string {
	return kind + " " + id[strings.LastIndex(id, "/")+1:] + " cannot be deleted because it is in use by the following resources: " +
		strings.Join(refs, ", ") + ". In order to delete the resource, remove the association with the listed resource(s)."
}

// subnetsNaming returns the ids of the subnets whose reference is id. They are
// named in the resource group of id.
func (m *Mock) subnetsNaming(ctx context.Context, id string, refOf func(*subnetData) string) []string {
	target, ok := driver.ParseAzureResourceID(id)
	if !ok {
		return nil
	}

	var out []string

	for _, subnet := range m.subnets.SortedValues() {
		vnet, ok := m.vpcs.Get(subnet.VPCID)
		if !ok || !strings.EqualFold(refOf(subnet), id) {
			continue
		}

		out = append(out, containers.ChildID(
			m.resourceID(ctx, target.ResourceGroup, typeVirtualNetworks, vnet.Tags[armVNetNameTag]), typeSubnets, subnet.Tags[armSubnetNameTag]))
	}

	return out
}

func (m *Mock) checkNSGUnused(ctx context.Context, nsgID string) error {
	id := m.nsgID(ctx, nsgID)
	if id == "" {
		return nil
	}

	refs := m.subnetsNaming(ctx, id, func(s *subnetData) string { return s.NetworkSecurityGroupID })

	for _, nic := range m.nics.SortedValues() {
		if strings.EqualFold(nic.NetworkSecurityGroupID, id) {
			refs = append(refs, m.resourceID(ctx, nic.ResourceGroup, "networkInterfaces", nic.Name))
		}
	}

	if len(refs) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureCodeInUseNetworkSecurityGroupCannotBeDeleted,
		inUseMessage("Network security group", id, refs))
}

func (m *Mock) checkRouteTableUnused(ctx context.Context, routeTableID string) error {
	id := m.routeTableID(ctx, routeTableID)
	refs := m.subnetsNaming(ctx, id, func(s *subnetData) string { return s.Tags[armSubnetRouteTableTag] })

	if len(refs) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureCodeInUseRouteTableCannotBeDeleted,
		inUseMessage("Route table", id, refs))
}

func (m *Mock) checkNATGatewayUnused(ctx context.Context, natGatewayID string) error {
	id := m.natGatewayID(ctx, natGatewayID)
	refs := m.subnetsNaming(ctx, id, func(s *subnetData) string { return s.Tags[armSubnetNATTag] })

	if len(refs) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureCodeInUseNatGatewayCannotBeDeleted,
		inUseMessage("Nat gateway", id, refs))
}

func (m *Mock) checkPublicIPUnused(ctx context.Context, allocationID string) error {
	id := m.publicIPID(ctx, allocationID)
	if id == "" {
		return nil
	}

	for _, nic := range m.nics.SortedValues() {
		for i := range nic.IPConfigs {
			if strings.EqualFold(nic.IPConfigs[i].PublicIPID, id) {
				return publicIPInUse(id, "a network interface ipConfiguration")
			}
		}
	}

	return nil
}

func publicIPInUse(id, user string) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodePublicIPAddressCannotBeDeleted,
		"Public IP address %s can not be deleted since it is still allocated to %s.", id, user)
}

// checkNamedSubnet checks the range of a subnet made through ARM, which has a
// name. A subnet without one is not held to the ARM rules.
func (m *Mock) checkNamedSubnet(ctx context.Context, vpcID string, tags map[string]string, cidr string) error {
	name := tags[armSubnetNameTag]
	if name == "" {
		return nil
	}

	return m.CheckSubnetRanges(ctx, vpcID, name, []string{cidr})
}

// CheckSubnetRanges checks the prefixes of the subnet name against its virtual
// network and the other subnets in it.
func (m *Mock) CheckSubnetRanges(ctx context.Context, vpcID, name string, prefixes []string) error {
	var space []string
	if vnet, ok := m.vpcs.Get(vpcID); ok {
		space = m.addressSpace(ctx, vnet)
	}

	for _, cidr := range prefixes {
		_, candidate, err := net.ParseCIDR(cidr)
		if err != nil {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid address prefix %q", cidr)
		}

		if !cidrWithinAny(candidate, space) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeNetcfgSubnetRangeOutsideVnet,
				"Subnet '%s' is not valid because its IP address range is outside the IP address range of the virtual network.", name)
		}

		if m.overlapsSibling(candidate, vpcID, name) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeNetcfgSubnetRangesOverlap,
				"Subnet '%s' is not valid because its IP address range overlaps with that of an existing subnet in the virtual network.", name)
		}
	}

	return nil
}

// checkAddressSpace refuses a prefix that is no CIDR block or carries host bits.
func checkAddressSpace(vnetName string, space []string) error {
	for _, p := range space {
		ip, block, err := net.ParseCIDR(p)
		if err != nil {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidCIDRNotation,
				"The address prefix %s in virtual network %s is not a valid CIDR notation.", p, vnetName)
		}

		if !ip.Equal(block.IP) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidCIDRNotation,
				"The address prefix %s in virtual network %s is not valid. For the given prefix length, the address prefix should be %s.",
				p, vnetName, block)
		}
	}

	return nil
}

// CheckSubnetsInSpace refuses an address space that is not valid or leaves out
// a subnet.
func (*Mock) CheckSubnetsInSpace(_ context.Context, vnetName string, space []string, subnets []driver.AzureSubnetRange) error {
	if err := checkAddressSpace(vnetName, space); err != nil {
		return err
	}

	for _, subnet := range subnets {
		_, candidate, err := net.ParseCIDR(subnet.CIDR)
		if err != nil || cidrWithinAny(candidate, space) {
			continue
		}

		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeNetcfgSubnetRangeOutsideVnet,
			"Subnet '%s' is not valid because its IP address range is outside the IP address range of virtual network '%s'.",
			subnet.Name, vnetName)
	}

	return nil
}

// overlapsSibling reports whether candidate overlaps a subnet of the virtual
// network other than name.
func (m *Mock) overlapsSibling(candidate *net.IPNet, vpcID, name string) bool {
	for _, subnet := range m.subnets.SortedValues() {
		if subnet.VPCID != vpcID || subnet.Tags[armSubnetNameTag] == name {
			continue
		}

		_, sibling, err := net.ParseCIDR(subnet.CIDRBlock)
		if err == nil && (sibling.Contains(candidate.IP) || candidate.Contains(sibling.IP)) {
			return true
		}
	}

	return false
}

// cidrWithinAny reports whether candidate falls entirely within at least one
// of the given address-space prefix strings.
func cidrWithinAny(candidate *net.IPNet, prefixes []string) bool {
	for _, p := range prefixes {
		_, parent, err := net.ParseCIDR(p)
		if err != nil {
			continue
		}

		if cidrWithin(candidate, parent) {
			return true
		}
	}

	return false
}

// cidrWithin reports whether candidate's entire address range falls inside
// parent: same IP family, a mask at least as specific, and both the network
// and broadcast addresses of candidate contained in parent.
func cidrWithin(candidate, parent *net.IPNet) bool {
	cOnes, cBits := candidate.Mask.Size()
	pOnes, pBits := parent.Mask.Size()

	if cBits != pBits {
		return false
	}

	if cOnes < pOnes {
		return false
	}

	return parent.Contains(candidate.IP) && parent.Contains(lastAddr(candidate))
}

// lastAddr returns the broadcast (highest) address of an IPv4 CIDR block.
func lastAddr(n *net.IPNet) net.IP {
	ip := n.IP.To4()
	if ip == nil {
		ip = n.IP
	}

	mask := n.Mask
	last := make(net.IP, len(ip))

	for i := range ip {
		last[i] = ip[i] | ^mask[i]
	}

	return last
}
