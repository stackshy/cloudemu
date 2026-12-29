package vnet

import (
	"context"
	"net"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// availableIPSuggestionLimit caps the alternate addresses CheckIPAddressAvailability
// suggests when the queried address is taken, matching the real API's sample
// response (5 suggestions).
const availableIPSuggestionLimit = 5

// checkIPAddrReservedHosts mirrors the Azure VNet subnet-address FAQ: the
// first four host addresses of every subnet are reserved (network address,
// default gateway, two Azure-internal), so suggestions start past them.
const checkIPAddrReservedHosts = 4

// checkIPAddressAvailability serves VirtualNetworksClient.CheckIPAddressAvailability:
// GET .../virtualNetworks/{name}/CheckIPAddressAvailability?ipAddress={ip}.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) checkIPAddressAvailability(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	vnet, err := findVNetByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	ipAddress := r.URL.Query().Get("ipAddress")

	ip := net.ParseIP(ipAddress).To4()
	if ip == nil {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid ipAddress query parameter"))
		return
	}

	subs, err := h.net.DescribeSubnets(r.Context(), nil)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	target := containingSubnet(subs, vnet.ID, ip)

	result := ipAddressAvailabilityResult{Available: true}

	if target != nil {
		used := h.usedIPsInSubnet(r.Context(), target.ID)

		if used[ipAddress] {
			result.Available = false
			result.AvailableIPAddresses = nextFreeIPs(target.CIDRBlock, used, availableIPSuggestionLimit)
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, result)
}

// containingSubnet returns the subnet of vpcID whose CIDR block contains ip,
// or nil when no subnet in the vnet covers it.
func containingSubnet(subs []netdriver.SubnetInfo, vpcID string, ip net.IP) *netdriver.SubnetInfo {
	for i := range subs {
		if subs[i].VPCID != vpcID {
			continue
		}

		_, cidr, err := net.ParseCIDR(subs[i].CIDRBlock)
		if err != nil {
			continue
		}

		if cidr.Contains(ip) {
			return &subs[i]
		}
	}

	return nil
}

// usedIPsInSubnet collects the private IPs already assigned to any NIC
// ipConfiguration in the subnet identified by its driver id.
func (h *Handler) usedIPsInSubnet(ctx context.Context, subnetDriverID string) map[string]bool {
	used := make(map[string]bool)

	svc, ok := h.net.(netdriver.AzureNetworkInterfaces)
	if !ok {
		return used
	}

	nics, err := svc.ListNetworkInterfaces(ctx, "")
	if err != nil {
		return used
	}

	subs, err := h.net.DescribeSubnets(ctx, nil)
	if err != nil {
		return used
	}

	for i := range nics {
		for j := range nics[i].IPConfigs {
			if nics[i].IPConfigs[j].PrivateIP == "" {
				continue
			}

			if resolveSubnetDriverID(ctx, h.net, subs, nics[i].IPConfigs[j].SubnetID) == subnetDriverID {
				used[nics[i].IPConfigs[j].PrivateIP] = true
			}
		}
	}

	return used
}

// nextFreeIPs returns up to limit host addresses in cidr, starting past
// Azure's reserved addresses, that are not present in used.
func nextFreeIPs(cidr string, used map[string]bool, limit int) []string {
	base, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil
	}

	baseV4 := base.To4()
	if baseV4 == nil {
		return nil
	}

	out := make([]string, 0, limit)

	for host := checkIPAddrReservedHosts; len(out) < limit; host++ {
		ip := addHostOffset(baseV4, host)
		if !ipNet.Contains(ip) {
			break
		}

		s := ip.String()
		if !used[s] {
			out = append(out, s)
		}
	}

	return out
}

// addHostOffset returns base (an IPv4 network address) plus n host addresses.
func addHostOffset(base net.IP, n int) net.IP {
	const octetSpan = 256

	v4 := base.To4()
	out := make(net.IP, len(v4))
	copy(out, v4)

	carry := n
	for i := len(out) - 1; i >= 0 && carry > 0; i-- {
		sum := int(out[i]) + carry
		out[i] = byte(sum % octetSpan) //nolint:gosec // sum % 256 is always within byte range
		carry = sum / octetSpan
	}

	return out
}

// ipAddressAvailabilityResult is the wire shape of IPAddressAvailabilityResult.
type ipAddressAvailabilityResult struct {
	Available            bool     `json:"available"`
	AvailableIPAddresses []string `json:"availableIPAddresses,omitempty"`
}

// subnetsToKeep lists the prefixes of the subnets a VNet PUT leaves in place:
// the inline subnets, or the stored ones when the body has none.
func (h *Handler) subnetsToKeep(ctx context.Context, rg, vnetName string, subs []subnetRequest) ([]netdriver.AzureSubnetRange, error) {
	var keep []netdriver.AzureSubnetRange

	if subs != nil {
		for i := range subs {
			for _, p := range subs[i].Properties.addressPrefixList() {
				keep = append(keep, netdriver.AzureSubnetRange{Name: subs[i].Name, CIDR: p})
			}
		}

		return keep, nil
	}

	existing, err := findVNetInGroup(ctx, h.net, rg, vnetName)
	if err != nil {
		return nil, nil //nolint:nilerr // a VNet that does not exist yet keeps no subnets
	}

	stored, err := h.net.DescribeSubnets(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range stored {
		if stored[i].VPCID == existing.ID {
			keep = append(keep, netdriver.AzureSubnetRange{
				Name: tagOr(stored[i].Tags, armSubnetTag, ""), CIDR: stored[i].CIDRBlock,
			})
		}
	}

	return keep, nil
}

// validateSubnetsInSpace checks, before a VNet PUT changes anything, that every
// subnet the VNet will keep fits the requested address space: the inline
// subnets of the body, or, when the body leaves properties.subnets out, the
// subnets already stored. ARM refuses the whole PUT with
// NetcfgSubnetRangeOutsideVnet when one would fall outside.
func (h *Handler) validateSubnetsInSpace(ctx context.Context, rg, vnetName string, prefixes []string,
	subs []subnetRequest,
) error {
	rules, ok := h.net.(netdriver.AzureSubnetRules)
	if len(prefixes) == 0 || !ok {
		return nil
	}

	keep, err := h.subnetsToKeep(ctx, rg, vnetName, subs)
	if err != nil {
		return err
	}

	return rules.CheckSubnetsInSpace(ctx, vnetName, prefixes, keep)
}
