package vpc

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// checkRules runs check against the provider's compute networking rules. A
// networking driver without them is Unimplemented.
func (h *Handler) checkRules(check func(netdriver.GCPNetworkRules) error) error {
	if h.rules == nil {
		return errNetResourcesUnsupported
	}

	return check(h.rules)
}

// writeRuleError answers a request that the provider's rules refuse. A stale
// fingerprint is 412, as writeNetError maps it.
func writeRuleError(w http.ResponseWriter, err error) {
	var missing *netdriver.GCPRequiredFieldError
	if errors.As(err, &missing) {
		gcprest.WriteError(w, http.StatusBadRequest, "required", cerrors.Message(err))
		return
	}

	writeNetError(w, err, false)
}

// networkSpec returns the fields of a network request that the provider checks.
func networkSpec(req *networkRequest) *netdriver.GCPNetworkSpec {
	spec := &netdriver.GCPNetworkSpec{
		Name: req.Name, IPv4Range: req.IPv4Range, MTU: req.Mtu,
		FirewallPolicyOrder: req.NetworkFirewallPolicyEnforcementOrder,
	}

	if req.RoutingConfig != nil {
		spec.RoutingMode = req.RoutingConfig.RoutingMode
	}

	return spec
}
