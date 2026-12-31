package vnet

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// checkIPAddressAvailability serves VirtualNetworksClient.CheckIPAddressAvailability:
// GET .../virtualNetworks/{name}/CheckIPAddressAvailability?ipAddress={ip}.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) checkIPAddressAvailability(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	svc, ok := h.net.(netdriver.AzureIPAvailabilities)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "address checks are not supported by this networking driver"))
		return
	}

	got, err := svc.CheckAzureIPAddress(r.Context(), rp.ResourceName, r.URL.Query().Get("ipAddress"))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, ipAddressAvailabilityResult{Available: got.Available, AvailableIPAddresses: got.Suggestions})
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
				Name: tagOr(stored[i].Tags, armSubnetTag, ""), CIDR: stored[i].CIDRBlock, Stored: true,
			})
		}
	}

	return keep, nil
}

// validateSubnetsInSpace checks, before a VNet PUT changes anything, that every
// subnet the VNet will keep fits the requested address space: the inline
// subnets of the body, or, when the body leaves properties.subnets out, the
// subnets already stored. ARM refuses the whole PUT with
// NetcfgSubnetRangeOutsideVnet when one would fall outside. An inline subnet
// must also have a valid prefix.
func (h *Handler) validateSubnetsInSpace(ctx context.Context, rg, vnetName string, prefixes []string,
	subs []subnetRequest,
) error {
	rules, ok := h.net.(netdriver.AzureSubnetRules)
	if !ok {
		return nil
	}

	keep, err := h.subnetsToKeep(ctx, rg, vnetName, subs)
	if err != nil {
		return err
	}

	return rules.CheckSubnetsInSpace(ctx, vnetName, prefixes, keep)
}
