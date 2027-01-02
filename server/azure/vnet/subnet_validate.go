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

// checkVNetPut asks the provider, before a VNet PUT changes anything, whether the
// network can have the address space and the subnets the PUT leaves it with.
func (h *Handler) checkVNetPut(ctx context.Context, rg, vnetName string, prefixes []string, subs []subnetRequest) error {
	puts, ok := h.net.(netdriver.AzureVNetPuts)
	if !ok {
		return nil
	}

	rules, ok := h.net.(netdriver.AzureSubnetRules)
	if !ok {
		return nil
	}

	put := netdriver.AzureVNetPut{ResourceGroup: rg, Name: vnetName, AddressPrefixes: prefixes}

	if subs != nil {
		put.Subnets = make([]netdriver.AzureVNetPutSubnet, 0, len(subs))
	}

	for i := range subs {
		put.Subnets = append(put.Subnets, netdriver.AzureVNetPutSubnet{
			Name: subs[i].Name, Prefixes: subs[i].Properties.addressPrefixList(),
		})
	}

	after, err := puts.AzureRangesAfterPut(ctx, &put)
	if err != nil {
		return err
	}

	return rules.CheckSubnetsInSpace(ctx, vnetName, after.AddressPrefixes, after.Subnets)
}
