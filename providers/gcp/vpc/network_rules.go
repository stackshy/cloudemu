package vpc

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock implements the compute networking rules.
var _ driver.GCPNetworkRules = (*Mock)(nil)

const (
	minNetworkMTU = 1300
	maxNetworkMTU = 8896
)

// CheckGCPNetworkInsert checks the name and settings of a new network, and
// rejects one with IPv4Range, the field that asks for a legacy network: Google
// Cloud no longer creates those.
func (*Mock) CheckGCPNetworkInsert(_ context.Context, spec *driver.GCPNetworkSpec) error {
	if err := checkName(spec.Name); err != nil {
		return err
	}

	if spec.IPv4Range != "" {
		return invalidField("resource.IPv4Range", spec.IPv4Range,
			"Legacy networks can no longer be created. Set autoCreateSubnetworks to create a VPC network.")
	}

	return checkNetworkSettings(spec)
}

// CheckGCPNetworkPatch checks the settings a patch changes on a network.
func (*Mock) CheckGCPNetworkPatch(_ context.Context, spec *driver.GCPNetworkSpec) error {
	return checkNetworkSettings(spec)
}

// checkName requires a valid compute resource name.
func checkName(name string) error {
	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "name required")
	}

	if !validRFC1035(name) {
		return invalidField("resource.name", name, "Must be a match of regex '"+nameRegex+"'")
	}

	return nil
}

// checkNetworkSettings validates the fields shared by insert and patch: the MTU
// range, the routing mode and the firewall policy enforcement order.
func checkNetworkSettings(spec *driver.GCPNetworkSpec) error {
	if spec.MTU != 0 && (spec.MTU < minNetworkMTU || spec.MTU > maxNetworkMTU) {
		return invalidField("resource.mtu", strconv.Itoa(int(spec.MTU)), "Must be between 1300 and 8896.")
	}

	switch spec.RoutingMode {
	case "", "REGIONAL", "GLOBAL":
	default:
		return invalidField("resource.routingConfig.routingMode", spec.RoutingMode, "Must be REGIONAL or GLOBAL.")
	}

	switch spec.FirewallPolicyOrder {
	case "", "AFTER_CLASSIC_FIREWALL", "BEFORE_CLASSIC_FIREWALL":
	default:
		return invalidField("resource.networkFirewallPolicyEnforcementOrder", spec.FirewallPolicyOrder,
			"Must be BEFORE_CLASSIC_FIREWALL or AFTER_CLASSIC_FIREWALL.")
	}

	return nil
}
