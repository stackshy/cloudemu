package eventhub

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

const segNetworkRuleSets = "networkRuleSets"

// serveNetworkRuleSet serves the namespace's networkRuleSets/default singleton.
func (h *Handler) serveNetworkRuleSet(w http.ResponseWriter, r *http.Request, ep ehPath) {
	var failed error

	azurearm.ServeNetworkRuleSet(w, r, ep.segs[1:], azurearm.NetworkRuleSetStore{
		Type: providerName + "/Namespaces/NetworkRuleSets",
		Load: func() (string, string, azurearm.NetworkRuleSetProps, bool) {
			set, err := h.hubs.GetNetworkRuleSet(r.Context(), ep.ref())
			if err != nil {
				failed = err
				return "", "", azurearm.NetworkRuleSetProps{}, false
			}

			return nsIDPrefix(ep), set.Location, networkRuleSetProps(set), true
		},
		Store: func(p *azurearm.NetworkRuleSetProps) (string, string, bool) {
			set, err := h.hubs.PutNetworkRuleSet(r.Context(), ep.ref(), networkRuleSetOf(p))
			if err != nil {
				failed = err
				return "", "", false
			}

			return nsIDPrefix(ep), set.Location, true
		},
		NotFound: func(w http.ResponseWriter) { writeErr(w, failed) },
	})
}

func networkRuleSetProps(set *driver.NetworkRuleSet) azurearm.NetworkRuleSetProps {
	p := azurearm.NetworkRuleSetProps{
		DefaultAction:               set.DefaultAction,
		PublicNetworkAccess:         set.PublicNetworkAccess,
		TrustedServiceAccessEnabled: set.TrustedServiceAccessEnabled,
		VirtualNetworkRules:         set.VirtualNetworkRules,
		IPRules:                     make([]azurearm.NetworkIPRule, 0, len(set.IPRules)),
	}
	for _, rule := range set.IPRules {
		p.IPRules = append(p.IPRules, azurearm.NetworkIPRule(rule))
	}

	return p
}

func networkRuleSetOf(p *azurearm.NetworkRuleSetProps) *driver.NetworkRuleSet {
	set := driver.NetworkRuleSet{
		DefaultAction:               p.DefaultAction,
		PublicNetworkAccess:         p.PublicNetworkAccess,
		TrustedServiceAccessEnabled: p.TrustedServiceAccessEnabled,
		VirtualNetworkRules:         p.VirtualNetworkRules,
		IPRules:                     make([]driver.IPRule, 0, len(p.IPRules)),
	}
	for _, rule := range p.IPRules {
		set.IPRules = append(set.IPRules, driver.IPRule(rule))
	}

	return &set
}
