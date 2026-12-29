package vnet

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	protoAny              = "*"
	provisioningSucceeded = "Succeeded"
)

// defaultSecurityRules builds the six built-in default rules for the NSG whose
// ARM id is nsgID.
func defaultSecurityRules(nsgID string) []securityRule {
	rules := netdriver.AzureDefaultNSGRules()
	out := make([]securityRule, 0, len(rules))

	for i := range rules {
		r := &rules[i]
		out = append(out, securityRule{
			Name: r.Name,
			ID:   nsgID + "/defaultSecurityRules/" + r.Name,
			Properties: securityRuleProps{
				Protocol:                 r.Protocol,
				SourceAddressPrefix:      r.SourceAddressPrefix,
				DestinationAddressPrefix: r.DestinationAddressPrefix,
				SourcePortRange:          r.SourcePortRange,
				DestinationPortRange:     r.DestinationPortRange,
				Access:                   r.Access,
				Priority:                 r.Priority,
				Direction:                r.Direction,
				ProvisioningState:        provisioningSucceeded,
			},
		})
	}

	return out
}

// toAzureNSGRules maps submitted wire security rules to the driver's stored
// representation. The rule name is preserved; empty ports/prefixes are kept
// verbatim so a Get round-trips exactly what the caller sent.
func toAzureNSGRules(in []securityRule) []netdriver.AzureNSGRule {
	out := make([]netdriver.AzureNSGRule, 0, len(in))

	for i := range in {
		p := in[i].Properties
		out = append(out, netdriver.AzureNSGRule{
			Name:                       in[i].Name,
			Description:                p.Description,
			Protocol:                   p.Protocol,
			SourceAddressPrefix:        p.SourceAddressPrefix,
			DestinationAddressPrefix:   p.DestinationAddressPrefix,
			SourceAddressPrefixes:      p.SourceAddressPrefixes,
			DestinationAddressPrefixes: p.DestinationAddressPrefixes,
			SourcePortRange:            p.SourcePortRange,
			DestinationPortRange:       p.DestinationPortRange,
			SourcePortRanges:           p.SourcePortRanges,
			DestinationPortRanges:      p.DestinationPortRanges,
			SourceASGs:                 refIDs(p.SourceApplicationSecurityGroups),
			DestinationASGs:            refIDs(p.DestinationApplicationSecurityGroups),
			Access:                     p.Access,
			Direction:                  p.Direction,
			Priority:                   p.Priority,
		})
	}

	return out
}

// fromAzureNSGRules maps stored driver rules back to their wire shape, stamping
// each rule's ARM id and a terminal provisioning state.
func fromAzureNSGRules(nsgID string, in []netdriver.AzureNSGRule) []securityRule {
	out := make([]securityRule, 0, len(in))

	for i := range in {
		r := in[i]
		out = append(out, securityRule{
			Name: r.Name,
			ID:   nsgID + "/securityRules/" + r.Name,
			Properties: securityRuleProps{
				Description:                          r.Description,
				Protocol:                             r.Protocol,
				SourceAddressPrefix:                  r.SourceAddressPrefix,
				DestinationAddressPrefix:             r.DestinationAddressPrefix,
				SourceAddressPrefixes:                r.SourceAddressPrefixes,
				DestinationAddressPrefixes:           r.DestinationAddressPrefixes,
				SourcePortRange:                      r.SourcePortRange,
				DestinationPortRange:                 r.DestinationPortRange,
				SourcePortRanges:                     r.SourcePortRanges,
				DestinationPortRanges:                r.DestinationPortRanges,
				SourceApplicationSecurityGroups:      toIDRefs(r.SourceASGs),
				DestinationApplicationSecurityGroups: toIDRefs(r.DestinationASGs),
				Access:                               r.Access,
				Priority:                             r.Priority,
				Direction:                            r.Direction,
				ProvisioningState:                    provisioningSucceeded,
			},
		})
	}

	return out
}

// azureMeta returns the Azure metadata surface if the networking driver
// implements it (the Azure provider does; AWS/GCP do not).
func (h *Handler) azureMeta() (netdriver.AzureNetworkMetadata, bool) {
	m, ok := h.net.(netdriver.AzureNetworkMetadata)

	return m, ok
}

// etagOf returns a stable etag for a Microsoft.Network ARM resource id, in the
// weak-validator form (W/"...") the real ARM API emits for VNets/NSGs/subnets.
func etagOf(id string) string {
	return azurearm.WeakETag(id)
}

// subResDefaultSecurityRules is the read-only DefaultSecurityRulesClient
// collection of an NSG; defaultRuleMaxDepth is its deepest route,
// {nsg}/defaultSecurityRules/{name}.
const (
	subResDefaultSecurityRules = "defaultSecurityRules"
	defaultRuleMaxDepth        = 3
)

// serveDefaultSecurityRules answers DefaultSecurityRulesClient List and Get:
// the six built-in rules every NSG carries. They cannot be written.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveDefaultSecurityRules(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, &rp, defaultRuleMaxDepth) {
		return
	}

	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	if _, err := findNSGInGroup(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	nsgID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeNSG, rp.ResourceName)
	rules := defaultSecurityRules(nsgID)

	if rp.SubResourceName == "" {
		azurearm.WriteJSON(w, http.StatusOK, securityRuleListResponse{Value: rules})
		return
	}

	for i := range rules {
		if strings.EqualFold(rules[i].Name, rp.SubResourceName) {
			azurearm.WriteJSON(w, http.StatusOK, rules[i])
			return
		}
	}

	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound,
		"Default security rule "+rp.SubResourceName+" not found in network security group "+rp.ResourceName+"."))
}
