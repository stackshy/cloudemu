package vpc

import (
	"context"
	"net"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ConnectorNetworkChecker returns the cross-check Serverless VPC Access runs on
// a connector insert: the network it names must exist in the networking store
// (the host project's, for a Shared VPC reference) and its ipCidrRange must not
// overlap a subnetwork range of that network. cidr may be empty to check the
// network alone.
func ConnectorNetworkChecker(n netdriver.Networking) func(ctx context.Context, project, network, cidr string) error {
	return func(ctx context.Context, project, network, cidr string) error {
		netCtx := projectctx.WithProject(ctx, refProject(network, project))

		v, err := findNetByName(netCtx, n, lastSegment(network))
		if err != nil {
			return cerrors.Newf(cerrors.NotFound, "network %q was not found", network)
		}

		want, ok := parseCIDR(cidr)
		if !ok {
			return nil
		}

		return overlapsSubnet(netCtx, n, v.ID, cidr, want)
	}
}

// overlapsSubnet reports an InvalidArgument error when cidr overlaps a primary
// or secondary range of one of the network's subnetworks.
func overlapsSubnet(ctx context.Context, n netdriver.Networking, vpcID, cidr string, want *net.IPNet) error {
	subnets, err := n.DescribeSubnets(ctx, nil)
	if err != nil {
		return err
	}

	for i := range subnets {
		if subnets[i].VPCID != vpcID {
			continue
		}

		if err := conflictWith(&subnets[i], []candidate{{want, cidr, true}}, ""); err != nil {
			return err
		}
	}

	return nil
}
