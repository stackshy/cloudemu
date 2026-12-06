package elasticache

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// SubnetResolver is the slice of the networking mock this package needs to
// derive a subnet group's VPC. Real ElastiCache infers VpcId from the member
// subnets, and callers tearing a VPC down list groups and match on that field,
// so it has to be resolved rather than left blank.
type SubnetResolver interface {
	DescribeSubnets(ctx context.Context, ids []string) ([]netdriver.SubnetInfo, error)
}

// SetSubnetResolver wires the networking mock in.
func (m *Mock) SetSubnetResolver(r SubnetResolver) {
	m.subnetResolver = r
}

// CreateCacheSubnetGroup creates a cache subnet group.
func (m *Mock) CreateCacheSubnetGroup(
	ctx context.Context, cfg cachedriver.SubnetGroupConfig,
) (*cachedriver.SubnetGroup, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "CacheSubnetGroupName is required")
	}

	if len(cfg.SubnetIDs) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "at least one subnet is required")
	}

	// The VPC lookup is a call into the networking mock, so it runs before mu
	// is taken.
	vpcID, err := m.resolveVPCID(ctx, cfg.SubnetIDs)
	if err != nil {
		return nil, err
	}

	sg := cachedriver.SubnetGroup{
		Name:        cfg.Name,
		Description: cfg.Description,
		SubnetIDs:   append([]string(nil), cfg.SubnetIDs...),
		VPCID:       vpcID,
		Status:      "Complete",
		ARN: "arn:aws:elasticache:" + regionctx.RegionOr(ctx, m.opts.Region) + ":" + m.opts.AccountID +
			":subnetgroup:" + cfg.Name,
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.subnetGroups.SetIfAbsent(cfg.Name, sg) {
		return nil, newFault(cerrors.AlreadyExists, FaultCacheSubnetGroupAlreadyExists,
			"cache subnet group %q already exists", cfg.Name)
	}

	out := sg
	out.SubnetIDs = append([]string(nil), sg.SubnetIDs...)

	return &out, nil
}

// DescribeCacheSubnetGroups returns the named groups, or all when none given.
func (m *Mock) DescribeCacheSubnetGroups(
	_ context.Context, names []string,
) ([]cachedriver.SubnetGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(names) == 0 {
		return m.subnetGroups.SortedValues(), nil
	}

	out := make([]cachedriver.SubnetGroup, 0, len(names))

	for _, n := range names {
		sg, ok := m.subnetGroups.Get(n)
		if !ok {
			return nil, subnetGroupNotFound(n)
		}

		out = append(out, sg)
	}

	return out, nil
}

// DeleteCacheSubnetGroup deletes a cache subnet group.
//
// Real ElastiCache refuses to delete a subnet group associated with any
// clusters: standalone cache clusters count, not only replication groups. A
// teardown that skipped this would leave the group deleted and a live cluster
// pointing at nothing. The scan and the delete run under mu, and clusters still
// being created count as users, so a concurrent create cannot slip in between.
func (m *Mock) DeleteCacheSubnetGroup(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if user, inUse := m.subnetGroupUser(name); inUse {
		return newFault(cerrors.FailedPrecondition, FaultCacheSubnetGroupInUse,
			"cache subnet group %q is in use by %q", name, user)
	}

	if !m.subnetGroups.Delete(name) {
		return subnetGroupNotFound(name)
	}

	return nil
}

// subnetGroupUser returns a cluster or replication group (stored or reserved)
// placed in the named subnet group. The caller holds mu.
func (m *Mock) subnetGroupUser(name string) (string, bool) {
	return m.firstUser(func(info *cachedriver.CacheInfo) bool {
		return info.SubnetGroupName == name
	}, func(rg *cachedriver.ReplicationGroup) bool {
		return rg.SubnetGroupName == name
	})
}

// firstUser returns the id of the first cluster or replication group, stored or
// reserved, matching the predicates. The caller holds mu.
func (m *Mock) firstUser(
	cacheUses func(*cachedriver.CacheInfo) bool, rgUses func(*cachedriver.ReplicationGroup) bool,
) (string, bool) {
	for _, cd := range m.caches.All() {
		if cacheUses(&cd.info) {
			return cd.info.Name, true
		}
	}

	for _, r := range m.cacheRes {
		if cacheUses(&r.record) {
			return r.record.Name, true
		}
	}

	groups := m.replicationGroups.All()
	for id := range groups {
		rg := groups[id]
		if rgUses(&rg) {
			return id, true
		}
	}

	for _, r := range m.rgRes {
		if rgUses(&r.record) {
			return r.record.ID, true
		}
	}

	return "", false
}

// resolveVPCID reports the VPC the member subnets belong to. As on AWS, every
// subnet must exist and all must be in one VPC, or the request fails with
// InvalidSubnet. Without a networking mock wired in there is nothing to check
// against, so the VPC is left empty.
func (m *Mock) resolveVPCID(ctx context.Context, subnetIDs []string) (string, error) {
	if m.subnetResolver == nil {
		return "", nil
	}

	subnets, err := m.subnetResolver.DescribeSubnets(ctx, subnetIDs)
	if cerrors.IsNotFound(err) {
		return "", newFault(cerrors.InvalidArgument, FaultInvalidSubnet, "%s", cerrors.Message(err))
	}

	if err != nil {
		return "", err
	}

	vpcID := ""

	for i := range subnets {
		switch {
		case vpcID == "":
			vpcID = subnets[i].VPCID
		case subnets[i].VPCID != vpcID:
			return "", newFault(cerrors.InvalidArgument, FaultInvalidSubnet,
				"subnets %s and %s are in different VPCs; a cache subnet group's subnets must all be in one VPC",
				subnets[0].ID, subnets[i].ID)
		}
	}

	return vpcID, nil
}

// ModifyCacheSubnetGroup replaces a cache subnet group's subnets and
// description. The new subnets are checked like a create's. AWS-only.
func (m *Mock) ModifyCacheSubnetGroup(
	ctx context.Context, cfg cachedriver.SubnetGroupConfig,
) (*cachedriver.SubnetGroup, error) {
	// An unknown group is reported before its new subnets are checked, as on
	// AWS. The subnet lookup calls into the networking mock, so it runs
	// without mu and the group is looked up again before the write.
	m.mu.Lock()
	exists := m.subnetGroups.Has(cfg.Name)
	m.mu.Unlock()

	if !exists {
		return nil, subnetGroupNotFound(cfg.Name)
	}

	var vpcID string

	if len(cfg.SubnetIDs) > 0 {
		id, err := m.resolveVPCID(ctx, cfg.SubnetIDs)
		if err != nil {
			return nil, err
		}

		vpcID = id
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	sg, ok := m.subnetGroups.Get(cfg.Name)
	if !ok {
		return nil, subnetGroupNotFound(cfg.Name)
	}

	if cfg.Description != "" {
		sg.Description = cfg.Description
	}

	if len(cfg.SubnetIDs) > 0 {
		sg.SubnetIDs = append([]string(nil), cfg.SubnetIDs...)
		sg.VPCID = vpcID
	}

	m.subnetGroups.Set(cfg.Name, sg)

	out := sg
	out.SubnetIDs = append([]string(nil), sg.SubnetIDs...)

	return &out, nil
}
