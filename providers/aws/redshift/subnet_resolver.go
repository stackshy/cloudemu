package redshift

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// SubnetResolver is the slice of the networking mock this package needs to
// derive a cluster subnet group's VPC and per-subnet availability zones. Real
// Redshift infers VpcId from the member subnets rather than taking it as input,
// and returns each subnet's availability zone on describe, so both have to be
// resolved, not left blank.
type SubnetResolver interface {
	DescribeSubnets(ctx context.Context, ids []string) ([]netdriver.SubnetInfo, error)
}

// SetSubnetResolver wires the networking mock in. Without it a subnet group
// still stores its members, but its VpcId is empty and the Subnets list carries
// no availability zones.
func (m *Mock) SetSubnetResolver(r SubnetResolver) {
	m.subnetResolver = r
}

// resolveSubnets reports the VPC the member subnets belong to and builds the
// per-subnet detail list (id + availability zone). A subnet that does not exist,
// or subnets in more than one VPC, give the InvalidSubnet fault. Without a
// resolver the ids are kept as given.
func (m *Mock) resolveSubnets(ctx context.Context, subnetIDs []string) (vpcID string, details []rdbdriver.RedshiftSubnet, err error) {
	if m.subnetResolver == nil || len(subnetIDs) == 0 {
		details = make([]rdbdriver.RedshiftSubnet, 0, len(subnetIDs))
		for _, id := range subnetIDs {
			details = append(details, rdbdriver.RedshiftSubnet{ID: id})
		}

		return "", details, nil
	}

	found, err := m.subnetResolver.DescribeSubnets(ctx, subnetIDs)
	if err != nil && !cerrors.IsNotFound(err) {
		return "", nil, err
	}

	return matchSubnets(subnetIDs, found)
}

// matchSubnets checks that every id was found and that all are in one VPC.
func matchSubnets(subnetIDs []string, found []netdriver.SubnetInfo) (vpcID string, details []rdbdriver.RedshiftSubnet, err error) {
	byID := make(map[string]netdriver.SubnetInfo, len(found))
	for i := range found {
		byID[found[i].ID] = found[i]
	}

	details = make([]rdbdriver.RedshiftSubnet, 0, len(subnetIDs))

	for _, id := range subnetIDs {
		subnet, ok := byID[id]
		if !ok {
			return "", nil, newFault(cerrors.InvalidArgument, "InvalidSubnet", "the requested subnet is not valid: %v", subnetIDs)
		}

		if vpcID != "" && subnet.VPCID != vpcID {
			return "", nil, newFault(cerrors.InvalidArgument, "InvalidSubnet", "not all of the subnets are in the same VPC: %v", subnetIDs)
		}

		vpcID = subnet.VPCID
		details = append(details, rdbdriver.RedshiftSubnet{ID: id, AvailabilityZone: subnet.AvailabilityZone})
	}

	return vpcID, details, nil
}

// ModifyClusterSubnetGroup replaces the subnets of a group. A nil description
// keeps the current one.
func (m *Mock) ModifyClusterSubnetGroup(
	ctx context.Context, name string, description *string, subnetIDs []string,
) (*rdbdriver.RedshiftSubnetGroup, error) {
	if len(subnetIDs) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "SubnetIds is required")
	}

	if !m.subnetGroups.Has(name) {
		return nil, cerrors.Newf(cerrors.NotFound, "subnet group %q not found", name)
	}

	// Resolve subnets before taking the lock: it calls into the VPC mock.
	vpcID, subnets, err := m.resolveSubnets(ctx, subnetIDs)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	sg, ok := m.subnetGroups.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "subnet group %q not found", name)
	}

	sg.SubnetIDs = cloneStrings(subnetIDs)
	sg.Subnets = subnets
	sg.VPCID = vpcID

	if description != nil {
		sg.Description = *description
	}

	m.subnetGroups.Set(name, sg)

	sg.Tags = m.tagsLocked(m.subnetGroupARN(name))
	sg.SubnetIDs = cloneStrings(sg.SubnetIDs)
	sg.Subnets = slices.Clone(sg.Subnets)

	return &sg, nil
}
