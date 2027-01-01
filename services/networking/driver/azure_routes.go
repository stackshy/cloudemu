package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

const azureNextHopVirtualAppliance = "VirtualAppliance"

// Validate checks a route as Azure does before it stores it: NextHopType is a
// RouteNextHopType value, and a VirtualAppliance, and only that, has a
// NextHopIPAddress.
// VirtualApplianceEcmp is not modeled: it needs the nextHopIpAddresses list.
func (r AzureRoute) Validate() error {
	switch r.NextHopType {
	case "VirtualNetworkGateway", "VnetLocal", "Internet", azureNextHopVirtualAppliance, "None":
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "invalid nextHopType %q", r.NextHopType)
	}

	if r.NextHopIPAddress != "" && r.NextHopType != azureNextHopVirtualAppliance {
		return cerrors.Newf(cerrors.InvalidArgument,
			"nextHopIpAddress is only allowed when nextHopType is %s", azureNextHopVirtualAppliance)
	}

	if r.NextHopIPAddress == "" && r.NextHopType == azureNextHopVirtualAppliance {
		return cerrors.Newf(cerrors.InvalidArgument,
			"nextHopIpAddress is required when nextHopType is %s", azureNextHopVirtualAppliance)
	}

	return nil
}
