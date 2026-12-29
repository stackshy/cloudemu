package loadbalancer

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	schemeInternal        = "INTERNAL"
	schemeInternalManaged = "INTERNAL_MANAGED"

	// Tags the VPC handler stamps on a subnetwork's driver record.
	subnetNameTag    = "cloudemu:gcpSubnetName"
	subnetNetworkTag = "cloudemu:gcpSubnetNet"
)

// SetNetworking wires the networking driver that resolves reserved addresses
// and auto subnetworks. It may be nil.
func (h *Handler) SetNetworking(n netdriver.Networking) {
	h.net = n
}

func isInternalScheme(s string) bool { return s == schemeInternal || s == schemeInternalManaged }

func lastSeg(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}

	return s
}

func refProjectOr(ref, fallback string) string {
	if p := scope.FromPath(ref); p != "" {
		return p
	}

	return fallback
}

// assignForwardingRuleIP settles the request's IP and subnetwork. A reference
// to a reserved address resolves to its IP. A regional INTERNAL /
// INTERNAL_MANAGED rule names the subnetwork it takes its IP from (an auto mode
// network's regional one when the body names only the network); the provider
// leases the IP there.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) assignForwardingRuleIP(ctx context.Context, rp gcprest.ResourcePath, req *forwardingRuleRequest) error {
	if req.IPAddress != "" {
		ip, err := netdriver.ResolveGCPAddressIP(ctx, h.net, rp.Project, scopeKeyOf(rp), "resource.IPAddress", req.IPAddress)
		if err != nil {
			return err
		}

		req.IPAddress = ip
	}

	if subnetRef := h.internalRuleSubnet(ctx, rp, req); subnetRef != "" {
		req.Subnetwork = subnetRef
	}

	return nil
}

// internalRuleSubnet is the subnetwork a regional internal rule allocates
// from, or "" when the rule does not allocate (other schemes, global rules,
// PSC endpoints, or no resolvable subnetwork).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) internalRuleSubnet(ctx context.Context, rp gcprest.ResourcePath, req *forwardingRuleRequest) string {
	if !isInternalScheme(req.LoadBalancingScheme) || rp.Scope != gcprest.ScopeRegions || h.net == nil || isPSCTarget(req.Target) {
		return ""
	}

	if req.Subnetwork != "" {
		return req.Subnetwork
	}

	return h.autoSubnetRef(ctx, req.Network, rp)
}

// autoSubnetRef is the subnetwork an auto-mode network has in the rule's region.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) autoSubnetRef(ctx context.Context, network string, rp gcprest.ResourcePath) string {
	if network == "" {
		return ""
	}

	netName := lastSeg(network)

	subnets, err := h.net.DescribeSubnets(scope.WithProject(ctx, refProjectOr(network, rp.Project)), nil)
	if err != nil {
		return ""
	}

	for i := range subnets {
		s := &subnets[i]
		if s.Tags[subnetNameTag] == netName && s.Tags[subnetNetworkTag] == netName && s.AvailabilityZone == rp.ScopeName {
			return "regions/" + rp.ScopeName + "/subnetworks/" + netName
		}
	}

	return ""
}
