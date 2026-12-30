package vpc

import (
	"context"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ec2filter"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// The filter names several resource types share.
const (
	filterVPCID            = "vpc-id"
	filterSubnetID         = "subnet-id"
	filterState            = "state"
	filterGroupID          = "group-id"
	filterInstanceID       = "instance-id"
	filterDescription      = "description"
	filterAssocSubnetID    = "association.subnet-id"
	filterPrefixListID     = "prefix-list-id"
	filterPrefixListName   = "prefix-list-name"
	filterTagKey           = "tag-key"
	filterCIDR             = "cidr"
	filterCIDRBlock        = "cidr-block"
	filterDHCPOptionsID    = "dhcp-options-id"
	filterDefault          = "default"
	filterValue            = "value"
	filterStatus           = "status"
	filterTagPrefix        = "tag:"
	filterAttachmentPrefix = "attachment."
)

const (
	// addressDomainVPC is the domain of every address: EC2-Classic is retired.
	addressDomainVPC = "vpc"
	// dhcpOptionsDefault is the DHCP option set of a VPC without one of its own.
	dhcpOptionsDefault = "default"
	attachmentAttached = "attached"
)

var _ driver.FilteredDescriber = (*Mock)(nil)

// checkDescribeFilters refuses a filter the type of resource does not have, as
// AWS does: matching nothing would tell a caller that a resource is gone, and
// matching everything would hand it resources it did not ask for.
func (m *Mock) checkDescribeFilters(resource any, filters []driver.DescribeFilter) error {
	for _, f := range filters {
		if _, known := m.matchDescribeFilter(resource, f); !known {
			return errInvalidFilter(f.Name)
		}
	}

	return nil
}

func (m *Mock) matchDescribeFilters(resource any, filters []driver.DescribeFilter) bool {
	for _, f := range filters {
		if matched, _ := m.matchDescribeFilter(resource, f); !matched {
			return false
		}
	}

	return true
}

// keepMatching returns the items that satisfy every filter.
func keepMatching[T any](m *Mock, items []T, filters []driver.DescribeFilter) []T {
	out := make([]T, 0, len(items))

	for i := range items {
		if m.matchDescribeFilters(&items[i], filters) {
			out = append(out, items[i])
		}
	}

	return out
}

// DescribeVPCsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeVPCs
func (m *Mock) DescribeVPCsFiltered(ctx context.Context, ids []string, filters []driver.DescribeFilter) ([]driver.VPCInfo, error) {
	items, err := m.DescribeVPCs(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.VPCInfo{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeSubnetsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeSubnets
func (m *Mock) DescribeSubnetsFiltered(ctx context.Context, ids []string, filters []driver.DescribeFilter) ([]driver.SubnetInfo, error) {
	items, err := m.DescribeSubnets(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.SubnetInfo{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeInternetGatewaysFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeInternetGateways
func (m *Mock) DescribeInternetGatewaysFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.InternetGateway, error) {
	items, err := m.DescribeInternetGateways(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.InternetGateway{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeNATGatewaysFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeNATGateways
func (m *Mock) DescribeNATGatewaysFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.NATGateway, error) {
	items, err := m.DescribeNATGateways(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.NATGateway{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeNetworkACLsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeNetworkACLs
func (m *Mock) DescribeNetworkACLsFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.NetworkACL, error) {
	items, err := m.DescribeNetworkACLs(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.NetworkACL{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeRouteTablesFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeRouteTables
func (m *Mock) DescribeRouteTablesFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.RouteTable, error) {
	items, err := m.DescribeRouteTables(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.RouteTable{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribePeeringConnectionsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribePeeringConnections
func (m *Mock) DescribePeeringConnectionsFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.PeeringConnection, error) {
	items, err := m.DescribePeeringConnections(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.PeeringConnection{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeAddressesFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeAddresses
func (m *Mock) DescribeAddressesFiltered(ctx context.Context, ids []string, filters []driver.DescribeFilter) ([]driver.ElasticIP, error) {
	items, err := m.DescribeAddresses(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.ElasticIP{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeDHCPOptionsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeDHCPOptions
func (m *Mock) DescribeDHCPOptionsFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.DHCPOptions, error) {
	items, err := m.DescribeDHCPOptions(ctx, ids)
	if err != nil {
		return nil, err
	}

	if err := m.checkDescribeFilters(&driver.DHCPOptions{}, filters); err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeNetworkInterfacesFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeNetworkInterfaces
func (m *Mock) DescribeNetworkInterfacesFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.NetworkInterface, error) {
	if err := m.checkDescribeFilters(&driver.NetworkInterface{}, filters); err != nil {
		return nil, err
	}

	items, err := m.DescribeNetworkInterfaces(ctx, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeSecurityGroupsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeSecurityGroups
func (m *Mock) DescribeSecurityGroupsFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.SecurityGroupInfo, error) {
	if err := m.checkDescribeFilters(&driver.SecurityGroupInfo{}, filters); err != nil {
		return nil, err
	}

	items, err := m.DescribeSecurityGroups(ctx, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeVPCEndpointsFiltered implements driver.FilteredDescriber. A filter that
// endpoints do not have matches none, so it isn't refused.
//
//cloudemu:name DescribeVPCEndpoints
func (m *Mock) DescribeVPCEndpointsFiltered(
	ctx context.Context, ids []string, filters []driver.DescribeFilter,
) ([]driver.VPCEndpoint, error) {
	items, err := m.DescribeVPCEndpoints(ctx, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribePrefixListsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribePrefixLists
func (m *Mock) DescribePrefixListsFiltered(
	ctx context.Context, region string, ids []string, filters []driver.DescribeFilter,
) ([]driver.ServicePrefixList, error) {
	if err := m.checkDescribeFilters(&driver.ServicePrefixList{}, filters); err != nil {
		return nil, err
	}

	items, err := m.DescribePrefixLists(ctx, region, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

// DescribeVisiblePrefixListsFiltered implements driver.FilteredDescriber.
//
//cloudemu:name DescribeManagedPrefixLists
func (m *Mock) DescribeVisiblePrefixListsFiltered(
	ctx context.Context, region string, ids []string, filters []driver.DescribeFilter,
) ([]driver.PrefixList, error) {
	if err := m.checkDescribeFilters(&driver.PrefixList{}, filters); err != nil {
		return nil, err
	}

	items, err := m.DescribeVisiblePrefixLists(ctx, region, ids)
	if err != nil {
		return nil, err
	}

	return keepMatching(m, items, filters), nil
}

func errInvalidFilter(name string) error {
	return errors.Newf(errors.InvalidArgument, "The filter '%s' is invalid", name)
}

// matchDescribeFilter reports whether resource satisfies f, and whether its type
// has that filter at all. One function answers both, so that the two can't drift
// apart.
//
//nolint:gocyclo // flat type dispatch; one case per resource type
func (m *Mock) matchDescribeFilter(resource any, f driver.DescribeFilter) (matched, known bool) {
	switch x := resource.(type) {
	case *driver.VPCInfo:
		return matchVPC(x, f)
	case *driver.SubnetInfo:
		return matchSubnet(x, f)
	case *driver.InternetGateway:
		return matchInternetGateway(x, f)
	case *driver.NATGateway:
		return matchNATGateway(x, f)
	case *driver.NetworkACL:
		return matchNetworkACL(x, f)
	case *driver.RouteTable:
		return matchRouteTable(x, f)
	case *driver.PeeringConnection:
		return matchPeering(x, f)
	case *driver.ElasticIP:
		return matchAddress(x, f)
	case *driver.DHCPOptions:
		return matchDHCPOptions(x, f)
	case *driver.NetworkInterface:
		return matchNetworkInterface(x, f)
	case *driver.SecurityGroupInfo:
		return matchSecurityGroup(x, f)
	case *driver.VPCEndpoint:
		return matchVPCEndpoint(x, f)
	case *driver.PrefixList:
		return m.matchPrefixList(x, f)
	case *driver.ServicePrefixList:
		return matchServicePrefixList(x, f)
	default:
		return false, false
	}
}

// matchTags matches the tag:<key> and tag-key filters.
func matchTags(f driver.DescribeFilter, tags map[string]string) (matched, known bool) {
	if key, ok := strings.CutPrefix(f.Name, filterTagPrefix); ok {
		v, has := tags[key]

		return has && ec2filter.MatchTag(f.Values, v), true
	}

	if f.Name != filterTagKey {
		return false, false
	}

	for k := range tags {
		if ec2filter.MatchTag(f.Values, k) {
			return true, true
		}
	}

	return false, true
}

func matchVPC(v *driver.VPCInfo, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterVPCID:
		return ec2filter.Match(f.Values, v.ID), true
	case filterCIDR, filterCIDRBlock, "cidr-block-association.cidr-block":
		return ec2filter.Match(f.Values, v.CIDRBlock), true
	case filterState:
		return ec2filter.Match(f.Values, v.State), true
	case filterDHCPOptionsID:
		return ec2filter.Match(f.Values, orDefaultStr(v.DhcpOptionsID, dhcpOptionsDefault)), true
	case "isDefault", "is-default":
		return ec2filter.Match(f.Values, strconv.FormatBool(v.IsDefault)), true
	default:
		return matchTags(f, v.Tags)
	}
}

func matchSubnet(s *driver.SubnetInfo, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterSubnetID:
		return ec2filter.Match(f.Values, s.ID), true
	case filterVPCID:
		return ec2filter.Match(f.Values, s.VPCID), true
	case filterCIDR, filterCIDRBlock, "cidrBlock":
		return ec2filter.Match(f.Values, s.CIDRBlock), true
	case "availability-zone", "availabilityZone":
		return ec2filter.Match(f.Values, s.AvailabilityZone), true
	case "availability-zone-id":
		return ec2filter.Match(f.Values, idgen.AWSZoneID(s.AvailabilityZone)), true
	case filterState:
		return ec2filter.Match(f.Values, s.State), true
	case "default-for-az", "defaultForAz":
		return ec2filter.Match(f.Values, strconv.FormatBool(s.IsDefault)), true
	case "map-public-ip-on-launch":
		return ec2filter.Match(f.Values, strconv.FormatBool(s.MapPublicIPOnLaunch)), true
	default:
		return matchTags(f, s.Tags)
	}
}

// matchInternetGateway matches the attachment as the API shows it: an attached
// gateway is "available", and one without a VPC has no attachment.
func matchInternetGateway(g *driver.InternetGateway, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case "internet-gateway-id":
		return ec2filter.Match(f.Values, g.ID), true
	case "attachment.vpc-id":
		return g.VpcID != "" && ec2filter.Match(f.Values, g.VpcID), true
	case "attachment.state":
		state := stateAvailable
		if g.State == IGWStateDetached {
			state = IGWStateDetached
		}

		return g.VpcID != "" && ec2filter.Match(f.Values, state), true
	default:
		return matchTags(f, g.Tags)
	}
}

func matchNATGateway(n *driver.NATGateway, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case "nat-gateway-id":
		return ec2filter.Match(f.Values, n.ID), true
	case filterVPCID:
		return ec2filter.Match(f.Values, n.VPCID), true
	case filterSubnetID:
		return ec2filter.Match(f.Values, n.SubnetID), true
	case filterState:
		return ec2filter.Match(f.Values, n.State), true
	default:
		return matchTags(f, n.Tags)
	}
}

func matchNetworkACL(a *driver.NetworkACL, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case "network-acl-id":
		return ec2filter.Match(f.Values, a.ID), true
	case filterVPCID:
		return ec2filter.Match(f.Values, a.VPCID), true
	case filterDefault:
		return ec2filter.Match(f.Values, strconv.FormatBool(a.IsDefault)), true
	case filterAssocSubnetID:
		for i := range a.Associations {
			if ec2filter.Match(f.Values, a.Associations[i].SubnetID) {
				return true, true
			}
		}

		return false, true
	default:
		return matchTags(f, a.Tags)
	}
}

// matchRouteTable matches the ids and associations of a table. Terraform waits
// for an association by association.route-table-association-id and expects one
// table back.
func matchRouteTable(rt *driver.RouteTable, f driver.DescribeFilter) (matched, known bool) {
	var field func(*driver.RouteTableAssociation) string

	switch f.Name {
	case "route-table-id":
		return ec2filter.Match(f.Values, rt.ID), true
	case filterVPCID:
		return ec2filter.Match(f.Values, rt.VPCID), true
	case "association.route-table-association-id":
		field = func(a *driver.RouteTableAssociation) string { return a.ID }
	case "association.route-table-id":
		field = func(a *driver.RouteTableAssociation) string { return orDefaultStr(a.RouteTableID, rt.ID) }
	case filterAssocSubnetID:
		field = func(a *driver.RouteTableAssociation) string { return a.SubnetID }
	case "association.main":
		field = func(a *driver.RouteTableAssociation) string { return strconv.FormatBool(a.Main) }
	default:
		return false, false
	}

	for i := range rt.Associations {
		if ec2filter.Match(f.Values, field(&rt.Associations[i])) {
			return true, true
		}
	}

	return false, true
}

func matchPeering(p *driver.PeeringConnection, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case "vpc-peering-connection-id":
		return ec2filter.Match(f.Values, p.ID), true
	case "status-code":
		return ec2filter.Match(f.Values, p.Status), true
	case "requester-vpc-info.vpc-id":
		return ec2filter.Match(f.Values, p.RequesterVPC), true
	case "accepter-vpc-info.vpc-id":
		return ec2filter.Match(f.Values, p.AccepterVPC), true
	default:
		return matchTags(f, p.Tags)
	}
}

func matchAddress(e *driver.ElasticIP, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case "allocation-id":
		return ec2filter.Match(f.Values, e.AllocationID), true
	case "public-ip":
		return ec2filter.Match(f.Values, e.PublicIP), true
	case "association-id":
		return ec2filter.Match(f.Values, e.AssociationID), true
	case filterInstanceID:
		return ec2filter.Match(f.Values, e.InstanceID), true
	case "domain":
		return ec2filter.Match(f.Values, addressDomainVPC), true
	default:
		return matchTags(f, e.Tags)
	}
}

// matchDHCPOptions matches key and value against the entries of the option set,
// such as key=domain-name-servers.
func matchDHCPOptions(d *driver.DHCPOptions, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterDHCPOptionsID:
		return ec2filter.Match(f.Values, d.ID), true
	case "key":
		for k := range d.Configuration {
			if ec2filter.Match(f.Values, k) {
				return true, true
			}
		}

		return false, true
	case filterValue:
		for _, vals := range d.Configuration {
			for _, v := range vals {
				if ec2filter.Match(f.Values, v) {
					return true, true
				}
			}
		}

		return false, true
	default:
		return matchTags(f, d.Tags)
	}
}

func matchNetworkInterface(eni *driver.NetworkInterface, f driver.DescribeFilter) (matched, known bool) {
	if f.Name == filterGroupID {
		for _, id := range eni.SecurityGroups {
			if ec2filter.Match(f.Values, id) {
				return true, true
			}
		}

		return false, true
	}

	field, ok := networkInterfaceField(eni, f.Name)

	return ok && ec2filter.Match(f.Values, field), ok
}

func networkInterfaceField(eni *driver.NetworkInterface, name string) (value string, known bool) {
	switch name {
	case filterVPCID:
		return eni.VPCID, true
	case filterSubnetID:
		return eni.SubnetID, true
	case filterStatus:
		return eni.Status, true
	case "network-interface-id":
		return eni.ID, true
	case filterDescription:
		return eni.Description, true
	case "source-dest-check":
		return strconv.FormatBool(eni.SourceDestCheck), true
	default:
		attachment, ok := strings.CutPrefix(name, filterAttachmentPrefix)
		if !ok {
			return "", false
		}

		return networkInterfaceAttachmentField(eni, attachment)
	}
}

func networkInterfaceAttachmentField(eni *driver.NetworkInterface, name string) (value string, known bool) {
	switch name {
	case filterInstanceID:
		return eni.InstanceID, true
	case "device-index":
		return strconv.Itoa(eni.DeviceIndex), true
	case "attachment-id":
		return eni.AttachmentID, true
	case filterStatus:
		// Attaching takes no time here, so there is no state on the way.
		if eni.InstanceID == "" {
			return "", true
		}

		return attachmentAttached, true
	default:
		return "", false
	}
}

func matchSecurityGroup(sg *driver.SecurityGroupInfo, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterGroupID:
		return ec2filter.Match(f.Values, sg.ID), true
	case "group-name":
		return ec2filter.Match(f.Values, sg.Name), true
	case filterVPCID:
		return ec2filter.Match(f.Values, sg.VPCID), true
	case filterDescription:
		return ec2filter.Match(f.Values, sg.Description), true
	default:
		return matchTags(f, sg.Tags)
	}
}

func matchVPCEndpoint(ep *driver.VPCEndpoint, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterVPCID:
		return ec2filter.Match(f.Values, ep.VPCID), true
	case "service-name":
		return ec2filter.Match(f.Values, ep.ServiceName), true
	case "vpc-endpoint-id":
		return ec2filter.Match(f.Values, ep.ID), true
	case "vpc-endpoint-type":
		return ec2filter.Match(f.Values, ep.EndpointType), true
	case "vpc-endpoint-state":
		return ec2filter.Match(f.Values, ep.State), true
	default:
		return matchTags(f, ep.Tags)
	}
}

// matchPrefixList matches a managed list. A list without an owner belongs to the
// account.
func (m *Mock) matchPrefixList(pl *driver.PrefixList, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterPrefixListID:
		return ec2filter.Match(f.Values, pl.ID), true
	case filterPrefixListName:
		return ec2filter.Match(f.Values, pl.Name), true
	case "owner-id":
		return ec2filter.Match(f.Values, orDefaultStr(pl.OwnerID, m.opts.AccountID)), true
	default:
		return matchTags(f, pl.Tags)
	}
}

func matchServicePrefixList(pl *driver.ServicePrefixList, f driver.DescribeFilter) (matched, known bool) {
	switch f.Name {
	case filterPrefixListID:
		return ec2filter.Match(f.Values, pl.ID), true
	case filterPrefixListName:
		return ec2filter.Match(f.Values, pl.Name), true
	default:
		return false, false
	}
}

var _ driver.SecurityGroupRuleDescriber = (*Mock)(nil)

// DescribeSecurityGroupRules implements driver.SecurityGroupRuleDescriber.
//
//cloudemu:name DescribeSecurityGroups
func (m *Mock) DescribeSecurityGroupRules(
	ctx context.Context, ruleIDs []string, filters []driver.DescribeFilter,
) ([]driver.SecurityGroupRuleInfo, error) {
	groupIDs, ids, err := ruleFilterIDs(ruleIDs, filters)
	if err != nil {
		return nil, err
	}

	groups, err := m.DescribeSecurityGroups(ctx, nil)
	if err != nil {
		return nil, err
	}

	var out []driver.SecurityGroupRuleInfo

	keep := func(groupID string, egress bool, rules []driver.SecurityRule) {
		for i := range rules {
			if (len(ids) == 0 || ec2filter.Match(ids, rules[i].RuleID)) && matchesTagFilters(filters, rules[i].Tags) {
				out = append(out, driver.SecurityGroupRuleInfo{GroupID: groupID, Egress: egress, Rule: rules[i]})
			}
		}
	}

	for i := range groups {
		if len(groupIDs) == 0 || ec2filter.Match(groupIDs, groups[i].ID) {
			keep(groups[i].ID, false, groups[i].IngressRules)
			keep(groups[i].ID, true, groups[i].EgressRules)
		}
	}

	return out, nil
}

// ruleFilterIDs collects the group and rule ids that the filters name, and
// refuses a filter that rules do not have.
func ruleFilterIDs(ruleIDs []string, filters []driver.DescribeFilter) (groupIDs, ids []string, err error) {
	ids = append(ids, ruleIDs...)

	for _, f := range filters {
		switch _, isTag := matchTags(f, nil); {
		case f.Name == filterGroupID:
			groupIDs = append(groupIDs, f.Values...)
		case f.Name == "security-group-rule-id":
			ids = append(ids, f.Values...)
		case !isTag:
			return nil, nil, errInvalidFilter(f.Name)
		}
	}

	return groupIDs, ids, nil
}

// matchesTagFilters reports whether tags satisfy the tag filters among filters.
func matchesTagFilters(filters []driver.DescribeFilter, tags map[string]string) bool {
	for _, f := range filters {
		if matched, isTag := matchTags(f, tags); isTag && !matched {
			return false
		}
	}

	return true
}
