package loadbalancer

import (
	"context"
	"encoding/json"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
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

// refRegionName returns the region and name of a subnetwork reference,
// defaulting the region to fallback for a bare name.
func refRegionName(ref, fallback string) (region, name string) {
	parts := strings.Split(ref, "/")
	region, name = fallback, parts[len(parts)-1]

	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "regions" {
			region = parts[i+1]
		}
	}

	return region, name
}

func refProjectOr(ref, fallback string) string {
	if p := projectctx.FromPath(ref); p != "" {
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
		ip, err := h.resolveIPAddress(ctx, rp, req.IPAddress)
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

// resolveIPAddress turns an IPAddress field into an IP: a literal IP is kept,
// a reference to a reserved address (URL, relative path or bare name) resolves
// to that address's IP, anything else is rejected.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resolveIPAddress(ctx context.Context, rp gcprest.ResourcePath, ref string) (string, error) {
	if net.ParseIP(ref) != nil {
		return ref, nil
	}

	if strings.ContainsAny(ref, " :") || (!strings.Contains(ref, "/") && strings.Contains(ref, ".")) {
		return "", cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.IPAddress': '%s'. Invalid IP address.", ref)
	}

	store, ok := netdriver.NetworkingAs[netdriver.GCPAddressStore](h.net)
	if !ok {
		return ref, nil
	}

	scope := addressRefScope(ref, scopeKeyOf(rp))

	addr, err := store.GetGCPAddress(ctx, refProjectOr(ref, rp.Project), scope, lastSeg(ref))
	if err != nil {
		return "", cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", ref)
	}

	var a struct {
		Address string `json:"address"`
	}

	if json.Unmarshal(addr.Body, &a) != nil || a.Address == "" {
		return "", cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.IPAddress': '%s'.", ref)
	}

	return a.Address, nil
}

// addressRefScope is the store scope an address reference names, or fallback
// for a bare name.
func addressRefScope(ref, fallback string) string {
	switch {
	case strings.Contains(ref, "global/addresses/"):
		return gcprest.ScopeGlobal
	case strings.Contains(ref, "regions/"):
		region, _ := refRegionName(ref, fallback)

		return region
	}

	return fallback
}

// autoSubnetRef is the subnetwork an auto-mode network has in the rule's region.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) autoSubnetRef(ctx context.Context, network string, rp gcprest.ResourcePath) string {
	if network == "" {
		return ""
	}

	netName := lastSeg(network)

	subnets, err := h.net.DescribeSubnets(projectctx.WithProject(ctx, refProjectOr(network, rp.Project)), nil)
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
