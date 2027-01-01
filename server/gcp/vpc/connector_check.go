package vpc

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ConnectorNetworkChecker returns the check Serverless VPC Access runs on a
// connector insert, in the project of the network: the host project for a
// Shared VPC reference. cidr may be empty to check the network alone.
func ConnectorNetworkChecker(n netdriver.Networking) func(ctx context.Context, project, network, cidr string) error {
	nets, ok := netdriver.NetworkingAs[netdriver.GCPNetworks](n)

	return func(ctx context.Context, project, network, cidr string) error {
		if !ok {
			return cerrors.New(cerrors.Unimplemented, "VPC connectors are not supported by this networking driver")
		}

		return nets.CheckConnectorRangeGCP(scope.WithProject(ctx, refProject(network, project)), network, cidr)
	}
}
