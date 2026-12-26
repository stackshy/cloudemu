package driver

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// The compute rules of networks, subnetworks and firewalls have no slot in the
// portable Networking model, and Cloud Routers, routes and addresses are stored
// as REST bodies, so the GCP provider checks requests for them through this
// OPTIONAL, type-asserted capability. AWS and Azure do not implement it.

// GCPNetworkRules checks requests against the rules of the compute networking
// resources and fills in their defaults. It changes no state. A refused request
// is InvalidArgument, a missing required field of some resources is
// GCPRequiredFieldError, and a missing or stale fingerprint is
// FailedPrecondition.
type GCPNetworkRules interface {
	// CheckGCPNetworkInsert checks the name and settings of a new network.
	CheckGCPNetworkInsert(ctx context.Context, spec *GCPNetworkSpec) error
	// CheckGCPNetworkPatch checks the settings a patch changes on a network.
	CheckGCPNetworkPatch(ctx context.Context, spec *GCPNetworkSpec) error
}

// GCPRequiredFieldError reports a required field that a request leaves out.
type GCPRequiredFieldError struct {
	Field string
}

func (e *GCPRequiredFieldError) Error() string {
	return "Required field '" + e.Field + "' not specified"
}

// Unwrap returns the canonical error for the failure.
func (e *GCPRequiredFieldError) Unwrap() error {
	return cerrors.New(cerrors.InvalidArgument, e.Error())
}

// GCPNetworkSpec holds the fields of a network request that have rules. An
// unset field is empty.
type GCPNetworkSpec struct {
	Name string
	// IPv4Range asks for a legacy network. Only an insert reads it.
	IPv4Range   string
	MTU         int32
	RoutingMode string
	// FirewallPolicyOrder is networkFirewallPolicyEnforcementOrder.
	FirewallPolicyOrder string
}
