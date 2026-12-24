package loadbalancer

import (
	"context"
	"encoding/json"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	schemeInternalManaged = "INTERNAL_MANAGED"

	// Tags the VPC handler stamps on a subnetwork's driver record.
	subnetNameTag    = "cloudemu:gcpSubnetName"
	subnetNetworkTag = "cloudemu:gcpSubnetNet"

	frProjectTag = "cloudemu:gcpFrProject"
)

// SetNetworking wires the networking and compute drivers so an internal
// forwarding rule can take its IP from a subnetwork. Either may be nil.
func (h *Handler) SetNetworking(n netdriver.Networking, c computedriver.Compute) {
	h.net = n
	h.compute = c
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

// assignForwardingRuleIP settles req.IPAddress. A reference to a reserved
// address resolves to its IP. A regional INTERNAL / INTERNAL_MANAGED rule takes
// a free IP from its subnetwork when it names none, and an explicit IP must lie
// inside the subnetwork and be free. The returned func releases the subnet's
// allocation lock; call it once the rule is stored.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) assignForwardingRuleIP(ctx context.Context, rp gcprest.ResourcePath, req *forwardingRuleRequest) (func(), error) {
	noop := func() {}

	if req.IPAddress != "" {
		ip, err := h.resolveIPAddress(ctx, rp, req.IPAddress)
		if err != nil {
			return noop, err
		}

		req.IPAddress = ip
	}

	subnetRef := h.internalRuleSubnet(ctx, rp, req)
	if subnetRef == "" {
		return noop, nil
	}

	region, name := refRegionName(subnetRef, rp.ScopeName)
	project := refProjectOr(subnetRef, rp.Project)
	unlock := ipalloc.LockSubnet(project, region, name)

	cidr, ok := h.subnetCIDR(ctx, project, region, name)
	if !ok {
		unlock()

		return noop, cerrors.Newf(cerrors.NotFound,
			"The resource 'projects/%s/regions/%s/subnetworks/%s' was not found", project, region, name)
	}

	if err := h.pickIP(ctx, req, cidr, project, region, name); err != nil {
		unlock()

		return noop, err
	}

	req.Subnetwork = subnetRef

	return unlock, nil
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

func (h *Handler) pickIP(ctx context.Context, req *forwardingRuleRequest, cidr, project, region, name string) error {
	used := h.heldIPs(ctx, project, region, name)

	if req.IPAddress == "" {
		h.addReservedAddressIPs(ctx, project, region, name, used)

		ip := ipalloc.FirstFree(cidr, used)
		if ip == "" {
			return cerrors.Newf(cerrors.ResourceExhausted, "subnetwork %s has no free IP addresses", name)
		}

		req.IPAddress = ip

		return nil
	}

	switch {
	case !ipalloc.Usable(cidr, req.IPAddress):
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.IPAddress': '%s'. Requested internal IP is outside the subnetwork '%s' range %s.",
			req.IPAddress, name, cidr)
	case used[req.IPAddress]:
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.IPAddress': '%s'. The IP address is already in use by another resource.", req.IPAddress)
	}

	return nil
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

func (h *Handler) subnetCIDR(ctx context.Context, project, region, name string) (string, bool) {
	subnets, err := h.net.DescribeSubnets(projectctx.WithProject(ctx, project), nil)
	if err != nil {
		return "", false
	}

	for i := range subnets {
		s := &subnets[i]
		if s.Tags[subnetNameTag] == name && (s.AvailabilityZone == "" || s.AvailabilityZone == region) {
			return s.CIDRBlock, true
		}
	}

	return "", false
}

// heldIPs collects IPs held by instances and by other forwarding rules in the
// subnetwork.
func (h *Handler) heldIPs(ctx context.Context, project, region, name string) map[string]bool {
	used := map[string]bool{}

	h.addInstanceIPs(ctx, project, region, name, used)

	for _, ip := range h.ReservedSubnetIPs(ctx, project, region, name) {
		used[ip] = true
	}

	return used
}

// addReservedAddressIPs marks IPs of INTERNAL addresses reserved in the
// subnetwork, which an ephemeral allocation must not take.
func (h *Handler) addReservedAddressIPs(ctx context.Context, project, region, name string, used map[string]bool) {
	store, ok := netdriver.NetworkingAs[netdriver.GCPAddressStore](h.net)
	if !ok {
		return
	}

	addrs, err := store.ListGCPAddresses(ctx, project, region)
	if err != nil {
		return
	}

	for i := range addrs {
		var a struct {
			Address    string `json:"address"`
			Subnetwork string `json:"subnetwork"`
		}

		if json.Unmarshal(addrs[i].Body, &a) == nil && a.Address != "" && lastSeg(a.Subnetwork) == name {
			used[a.Address] = true
		}
	}
}

// ReservedSubnetIPs returns the IPs internal forwarding rules hold in a
// subnetwork, so instance and address allocators avoid them.
func (h *Handler) ReservedSubnetIPs(ctx context.Context, project, region, subnet string) []string {
	lbs, err := h.lb.DescribeLoadBalancers(projectctx.AllProjects(ctx), nil)
	if err != nil {
		return nil
	}

	var ips []string

	for i := range lbs {
		if ip := internalRuleIP(&lbs[i], project, region, subnet); ip != "" {
			ips = append(ips, ip)
		}
	}

	return ips
}

func internalRuleIP(lb *lbdriver.LBInfo, project, region, subnet string) string {
	sub := lb.Tags[frSubnetworkTag]
	ip := lb.Tags[frIPAddressTag]

	if ip == "" || sub == "" || lb.Tags[frScopeTag] != region || !isInternalScheme(lb.Tags[frSchemeTag]) || lastSeg(sub) != subnet {
		return ""
	}

	if owner := refProjectOr(sub, lb.Tags[frProjectTag]); owner != "" && owner != project {
		return ""
	}

	return ip
}

func (h *Handler) addInstanceIPs(ctx context.Context, project, region, name string, used map[string]bool) {
	if h.compute == nil {
		return
	}

	instances, err := h.compute.DescribeInstances(projectctx.AllProjects(ctx), nil, nil)
	if err != nil {
		return
	}

	for i := range instances {
		inst := &instances[i]
		if inst.PrivateIP == "" || lastSeg(inst.SubnetID) != name || refProjectOr(inst.SubnetID, project) != project {
			continue
		}

		if r, _ := refRegionName(inst.SubnetID, region); r == region {
			used[inst.PrivateIP] = true
		}
	}
}
