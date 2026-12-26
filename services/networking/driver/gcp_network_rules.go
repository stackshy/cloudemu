package driver

import (
	"context"
	"encoding/json"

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

	// CheckGCPSubnetworkInsert checks the fields of a new subnetwork that do not
	// depend on other resources, and returns the flow log settings to store as
	// JSON, or "" when the request sets none.
	CheckGCPSubnetworkInsert(ctx context.Context, spec *GCPSubnetworkSpec) (logConfig string, err error)
	// CheckGCPSubnetworkPatch checks a patch of the subnetwork cur, and returns
	// the flow log settings to store as JSON. They are "" when the request leaves
	// them alone or clears them.
	CheckGCPSubnetworkPatch(ctx context.Context, cur *GCPSubnetworkState, spec *GCPSubnetworkSpec) (logConfig string, err error)
	// CheckGCPSubnetworkRanges checks a subnetwork's own ranges: the syntax, size
	// and name of the secondary ones, and that none overlap each other.
	CheckGCPSubnetworkRanges(ctx context.Context, primary string, secondary []GCPSecondaryRange) error
	// CheckGCPSubnetworkExpansion checks that expanded is a valid primary range
	// that strictly contains the current one.
	CheckGCPSubnetworkExpansion(ctx context.Context, current, expanded string) error

	// CheckGCPFirewallInsert checks the name and fields of a new firewall rule.
	CheckGCPFirewallInsert(ctx context.Context, spec *GCPFirewallSpec) error
	// CheckGCPFirewallChange checks the fields a patch or update sends for the
	// firewall rule cur of project. The network and direction are immutable.
	CheckGCPFirewallChange(ctx context.Context, project string, cur, spec *GCPFirewallSpec) error
	// CheckGCPFirewallActions checks the allowed and denied lists of a firewall
	// rule as a patch or update leaves it.
	CheckGCPFirewallActions(ctx context.Context, spec *GCPFirewallSpec) error
	// GCPFirewallDefaults returns spec with an omitted network, direction and
	// priority filled in.
	GCPFirewallDefaults(ctx context.Context, spec *GCPFirewallSpec) *GCPFirewallSpec

	// CheckGCPRouterInsert checks the name and fields of a new Cloud Router.
	CheckGCPRouterInsert(ctx context.Context, name string, body json.RawMessage) error
	// CheckGCPRouterChange checks the body a patch or update sends for the Cloud
	// Router prior of project, and next, the router as the request leaves it: it
	// must stay on its network.
	CheckGCPRouterChange(ctx context.Context, project string, prior, body, next json.RawMessage) error
	// CheckGCPRouteInsert checks the name and fields of a new route, and returns
	// its priority: the requested one or the default.
	CheckGCPRouteInsert(ctx context.Context, name string, body json.RawMessage) (priority int, err error)

	// CheckGCPPeeringInsert checks the fields of a new network peering.
	CheckGCPPeeringInsert(ctx context.Context, spec *GCPPeeringSpec) error
	// CheckGCPPeeringChange checks a request that updates or removes the peering
	// it names.
	CheckGCPPeeringChange(ctx context.Context, spec *GCPPeeringSpec) error

	// CheckGCPAddressInsert checks the name and body of a new address.
	CheckGCPAddressInsert(ctx context.Context, addr GCPAddress) error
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

// GCPSubnetworkSpec holds the fields of a subnetwork request that have rules. An
// unset field is empty or nil.
type GCPSubnetworkSpec struct {
	Name           string
	IPCIDRRange    string
	Purpose        string
	StackType      string
	Role           string
	EnableFlowLogs *bool
	// LogConfig is the raw logConfig block, so a patch can tell an omitted
	// setting from a null one.
	LogConfig json.RawMessage
	// Fingerprint is the one the caller read. Only a patch needs it.
	Fingerprint string
}

// GCPSubnetworkState is what a patch check needs to know about the subnetwork as
// it is. LogConfig is its flow log settings as an earlier check returned them.
type GCPSubnetworkState struct {
	Fingerprint string
	Purpose     string
	LogConfig   string
}

// GCPSecondaryRange is one secondary IP range of a subnetwork.
type GCPSecondaryRange struct {
	RangeName   string
	IPCIDRRange string
}

// GCPFirewallSpec holds the fields of a firewall rule that have rules. An unset
// field is empty or nil.
type GCPFirewallSpec struct {
	Name              string
	Network           string
	Direction         string
	Priority          *int
	SourceRanges      []string
	DestinationRanges []string
	Allowed           []GCPFirewallRule
	Denied            []GCPFirewallRule
}

// GCPFirewallRule is one entry of a firewall rule's allowed or denied list.
type GCPFirewallRule struct {
	IPProtocol string
	Ports      []string
}

// GCPPeeringSpec holds the fields of a network peering request that have rules.
// An unset field is empty.
type GCPPeeringSpec struct {
	Name string
	// NameField is the request field that Name came from, for the error.
	NameField      string
	StackType      string
	UpdateStrategy string
}
