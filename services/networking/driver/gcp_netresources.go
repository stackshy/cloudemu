package driver

import (
	"context"
	"encoding/json"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Collections of the GCP-only networking resources, as named in compute REST
// paths.
const (
	GCPColFirewallPolicies = "firewallPolicies"
	GCPColVPNGateways      = "vpnGateways"
	GCPColVPNTunnels       = "vpnTunnels"
	GCPColExternalGateways = "externalVpnGateways"
	GCPColInterconnects    = "interconnects"
	GCPColAttachments      = "interconnectAttachments"
	GCPColPacketMirrorings = "packetMirrorings"
	GCPColDelegated        = "publicDelegatedPrefixes"
	GCPColAdvertised       = "publicAdvertisedPrefixes"
	GCPColRouters          = "routers"
	GCPColRoutes           = "routes"
)

// GCPNetworkNameTag is the internal tag holding a GCP network's compute name.
const GCPNetworkNameTag = "cloudemu:gcpNetName"

// GCPAutoSubnetTag marks ("true") a subnetwork that belongs to an auto mode
// network, so deleting the network deletes it too.
const GCPAutoSubnetTag = "cloudemu:gcpAutoCreated"

// Reasons of the Compute Engine network errors that a FailedPrecondition alone
// does not tell apart.
// https://cloud.google.com/compute/docs/troubleshooting/troubleshooting-api-errors
const (
	// GCPReasonConditionNotMet is a fingerprint that is not the current one.
	GCPReasonConditionNotMet = "conditionNotMet"
	// GCPReasonResourceInUse is a delete of a resource another one still uses.
	GCPReasonResourceInUse = "resourceInUseByAnotherResource"
)

// GCPSameFingerprint compares two base64 fingerprints in either alphabet:
// gcloud re-encodes the one it read with the URL-safe one before sending it
// back.
func GCPSameFingerprint(a, b string) bool {
	return gcpStandardBase64(a) == gcpStandardBase64(b)
}

func gcpStandardBase64(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '-':
			return '+'
		case '_':
			return '/'
		}

		return r
	}, s)
}

// The GCP-only networking collections (firewall policies, HA VPN,
// interconnects, packet mirroring, public prefixes, Cloud Routers and static
// routes) have no portable equivalent, so the GCP provider serves them through
// this OPTIONAL, type-asserted capability. AWS and Azure do not implement it.
//
// A resource body is the compute REST resource as JSON. References inside it are
// stored as relative "projects/..." paths; the wire layer expands them into
// self links.

// Scopes of a GCPNetKey besides a region name.
const (
	GCPScopeGlobal = "global"
	// GCPScopeOrganization holds hierarchical firewall policies, which belong
	// to an organization or folder and not to a project.
	GCPScopeOrganization = "organization"
)

// GCPNetKey addresses one resource. Scope is GCPScopeGlobal,
// GCPScopeOrganization or a region name.
type GCPNetKey struct {
	Collection string
	Project    string
	Scope      string
	Name       string
}

// GCPNetResource is one stored resource.
type GCPNetResource struct {
	GCPNetKey
	ID   string
	Body json.RawMessage
}

// GCPPolicyRuleRef names a rule of a firewall policy. Mirroring selects the
// packet mirroring rule list instead of the firewall rule list.
type GCPPolicyRuleRef struct {
	Policy    GCPNetKey
	Priority  int64
	Mirroring bool
}

// GCPNetResourceStore is the GCP-only networking resource surface.
type GCPNetResourceStore interface {
	// CreateGCPNetResource validates body, fills the server-assigned fields and
	// stores it. An organization firewall policy is given a numeric name.
	CreateGCPNetResource(ctx context.Context, key GCPNetKey, body json.RawMessage) (*GCPNetResource, error)
	// PutGCPNetResource stores body, replacing any resource under key. The
	// NATs of a router get the idle timeouts they leave out.
	// It is how Cloud Routers and routes, whose rules live in the wire layer,
	// are kept with the rest of the provider state.
	PutGCPNetResource(ctx context.Context, key GCPNetKey, body json.RawMessage) error
	GetGCPNetResource(ctx context.Context, key GCPNetKey) (*GCPNetResource, error)
	// ListGCPNetResources returns a collection ordered by scope then name. An
	// empty scope lists every scope; an empty project every project.
	ListGCPNetResources(ctx context.Context, collection, project, scope string) ([]GCPNetResource, error)
	// PatchGCPNetResource merges patch into the resource. A stale fingerprint
	// returns GCPReasonConditionNotMet and an immutable field InvalidArgument.
	PatchGCPNetResource(ctx context.Context, key GCPNetKey, patch json.RawMessage) (*GCPNetResource, error)
	// DeleteGCPNetResource removes the resource, or returns GCPReasonResourceInUse
	// while another resource still refers to it.
	DeleteGCPNetResource(ctx context.Context, key GCPNetKey) error
	SetGCPNetResourceLabels(ctx context.Context, key GCPNetKey, labels map[string]string, fingerprint string) error
	// MoveGCPFirewallPolicy gives an organization firewall policy a new parent.
	MoveGCPFirewallPolicy(ctx context.Context, key GCPNetKey, parent string) error

	AddGCPPolicyRule(ctx context.Context, ref GCPPolicyRuleRef, rule json.RawMessage) error
	GetGCPPolicyRule(ctx context.Context, ref GCPPolicyRuleRef) (json.RawMessage, error)
	PatchGCPPolicyRule(ctx context.Context, ref GCPPolicyRuleRef, patch json.RawMessage) error
	RemoveGCPPolicyRule(ctx context.Context, ref GCPPolicyRuleRef) error
	CloneGCPPolicyRules(ctx context.Context, dst, src GCPNetKey) error
	AddGCPPolicyAssociation(ctx context.Context, key GCPNetKey, assoc json.RawMessage, replace bool) error
	GetGCPPolicyAssociation(ctx context.Context, key GCPNetKey, name string) (json.RawMessage, error)
	RemoveGCPPolicyAssociation(ctx context.Context, key GCPNetKey, name string) error
	// ListGCPPolicyAssociations returns the associations of the organization
	// policies attached to target.
	ListGCPPolicyAssociations(ctx context.Context, target string) ([]json.RawMessage, error)
	// GCPEffectivePolicies returns the network firewall policies that apply to
	// the network at networkPath, adding the regional ones when region is set.
	GCPEffectivePolicies(ctx context.Context, networkPath, region string) ([]json.RawMessage, error)
	// GCPNetworkUser returns the path of the first route, router, VPN
	// gateway, packet mirroring, firewall policy or VPC_PEERING range that
	// refers to the network, or "". DeleteVPC refuses while there is one.
	GCPNetworkUser(ctx context.Context, networkPath string) string
	// GCPVPNGatewayStatus returns the tunnels of a HA VPN gateway, grouped by
	// peer gateway.
	GCPVPNGatewayStatus(ctx context.Context, key GCPNetKey) (json.RawMessage, error)
}

// NetworkingUnwrapper is implemented by a driver that wraps another one, so
// the optional capabilities of the inner driver stay reachable through it.
type NetworkingUnwrapper interface {
	UnwrapNetworking() Networking
}

// NetworkingAs returns n, or the first driver it wraps, as a T.
func NetworkingAs[T any](n Networking) (T, bool) {
	for n != nil {
		if t, ok := n.(T); ok {
			return t, true
		}

		u, ok := n.(NetworkingUnwrapper)
		if !ok {
			break
		}

		n = u.UnwrapNetworking()
	}

	var zero T

	return zero, false
}

// GCPInUse is the detail of a delete refused because another resource uses the
// one it is for. Both are paths such as "projects/p/zones/z/disks/d".
type GCPInUse struct {
	Kind     string
	Resource string
	User     string
}

// Refusal is the error, with each path after base.
func (u GCPInUse) Refusal(base string) *cerrors.Error {
	return cerrors.WithDetail(cerrors.NewReason(cerrors.FailedPrecondition, GCPReasonResourceInUse,
		"The "+u.Kind+" resource '"+base+u.Resource+"' is already being used by '"+base+u.User+"'"), u)
}
