package vnet

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// listEffectiveNSGs serves InterfacesClient.BeginListEffectiveNetworkSecurityGroups:
// POST .../networkInterfaces/{nic}/effectiveNetworkSecurityGroups. It returns
// one EffectiveNetworkSecurityGroup entry per NSG that actually applies to the
// NIC: its own networkSecurityGroup association and its (primary
// ipConfiguration's) subnet's networkSecurityGroup association, each carrying
// that NSG's custom rules plus the six built-in defaults, matching real ARM's
// merged view of "what traffic this NIC actually sees".
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listEffectiveNSGs(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkInterfaces,
) {
	links, ok := svc.(netdriver.AzureSecurityGroupLinks)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "effective network security groups are not available"))
		return
	}

	groups, err := links.ListAzureEffectiveNSGs(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	nicID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeNIC, rp.ResourceName)
	out := effectiveNSGListResponse{Value: make([]effectiveNSG, 0, len(groups))}

	for i := range groups {
		assoc := effectiveNSGAssociation{NetworkInterface: &armIDRef{ID: nicID}}
		if groups[i].SubnetID != "" {
			assoc = effectiveNSGAssociation{Subnet: &armIDRef{ID: groups[i].SubnetID}}
		}

		out.Value = append(out.Value, effectiveNSG{
			Association:            assoc,
			EffectiveSecurityRules: toEffectiveRules(groups[i].Rules),
			NetworkSecurityGroup:   armIDRef{ID: groups[i].ID},
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// toEffectiveRules names the rules the way ARM does: "securityRules/{name}" and
// "defaultSecurityRules/{name}".
func toEffectiveRules(custom []netdriver.AzureNSGRule) []effectiveSecurityRule {
	defaults := netdriver.AzureDefaultNSGRules()
	out := make([]effectiveSecurityRule, 0, len(custom)+len(defaults))

	add := func(prefix string, rules []netdriver.AzureNSGRule) {
		for i := range rules {
			r := &rules[i]
			out = append(out, effectiveSecurityRule{
				Name:                     prefix + r.Name,
				Protocol:                 effectiveProtocol(r.Protocol),
				SourcePortRange:          r.SourcePortRange,
				DestinationPortRange:     r.DestinationPortRange,
				SourceAddressPrefix:      r.SourceAddressPrefix,
				DestinationAddressPrefix: r.DestinationAddressPrefix,
				Access:                   r.Access,
				Priority:                 r.Priority,
				Direction:                r.Direction,
			})
		}
	}

	add("securityRules/", custom)
	add("defaultSecurityRules/", defaults)

	return out
}

// effectiveProtocol maps the wire security-rule protocol ("*", "Tcp", ...) to
// the distinct EffectiveSecurityRuleProtocol vocabulary real ARM uses for this
// endpoint, which spells the wildcard "All" rather than "*".
func effectiveProtocol(p string) string {
	if p == protoAny {
		return "All"
	}

	return p
}
