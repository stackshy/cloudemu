package eks

import (
	"context"

	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// SubnetResolver is the slice of the networking mock EKS needs to derive a
// cluster's VPC from its subnets. Real EKS infers resourcesVpcConfig.vpcId from
// the subnets passed to CreateCluster rather than taking it as input.
type SubnetResolver interface {
	DescribeSubnets(ctx context.Context, ids []string) ([]netdriver.SubnetInfo, error)
}

// SetSubnetResolver wires the networking mock in so DescribeCluster can report
// the VPC the cluster's subnets belong to. Without it vpcId is left empty.
func (m *Mock) SetSubnetResolver(r SubnetResolver) {
	m.mu.Lock()
	m.subnetResolver = r
	m.mu.Unlock()
}

// resolveVpcID returns the VPC that the given subnets belong to, or "" when no
// resolver is wired or none of the subnets resolve. Callers do not hold m.mu:
// the networking mock is another service.
func (m *Mock) resolveVpcID(ctx context.Context, subnetIDs []string) string {
	infos := m.describeSubnets(ctx, subnetIDs)
	for i := range infos {
		if infos[i].VPCID != "" {
			return infos[i].VPCID
		}
	}

	return ""
}

// describeSubnets returns the subnets the networking mock knows, nil when none
// is wired. Callers do not hold m.mu.
func (m *Mock) describeSubnets(ctx context.Context, subnetIDs []string) []netdriver.SubnetInfo {
	m.mu.RLock()
	r := m.subnetResolver
	m.mu.RUnlock()

	if r == nil || len(subnetIDs) == 0 {
		return nil
	}

	subnets, err := r.DescribeSubnets(ctx, subnetIDs)
	if err != nil {
		return nil
	}

	return subnets
}
