package servicebus

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const segNetworkRuleSets = "networkRuleSets"

// serveNetworkRuleSet serves the namespace's networkRuleSets/default singleton.
func (h *Handler) serveNetworkRuleSet(w http.ResponseWriter, r *http.Request, sp sbPath) {
	var (
		ns  *mqdriver.AzureNamespace
		err error
	)

	azurearm.ServeNetworkRuleSet(w, r, sp.segs[1:], azurearm.NetworkRuleSetStore{
		Type: providerName + "/Namespaces/NetworkRuleSets",
		Load: func() (string, string, azurearm.NetworkRuleSetProps, bool) {
			if ns, err = h.sb.GetNamespace(r.Context(), sp.ref()); err != nil {
				return "", "", azurearm.NetworkRuleSetProps{}, false
			}

			return nsIDPrefix(sp), ns.Location, azurearm.CloneNetworkRuleSet(fromNetworkRuleSet(ns.NetworkRuleSet)), true
		},
		Store: func(p *azurearm.NetworkRuleSetProps) (string, string, bool) {
			if ns, err = h.sb.SetNetworkRuleSet(r.Context(), sp.ref(), toNetworkRuleSet(p)); err != nil {
				return "", "", false
			}

			return nsIDPrefix(sp), ns.Location, true
		},
		NotFound: func(w http.ResponseWriter) { writeErr(w, err) },
	})
}

func toNetworkRuleSet(p *azurearm.NetworkRuleSetProps) *mqdriver.AzureNetworkRuleSet {
	out := &mqdriver.AzureNetworkRuleSet{
		DefaultAction:               p.DefaultAction,
		PublicNetworkAccess:         p.PublicNetworkAccess,
		TrustedServiceAccessEnabled: p.TrustedServiceAccessEnabled,
		VirtualNetworkRules:         p.VirtualNetworkRules,
	}

	for _, rule := range p.IPRules {
		out.IPRules = append(out.IPRules, mqdriver.AzureNetworkIPRule(rule))
	}

	return out
}

func fromNetworkRuleSet(rules *mqdriver.AzureNetworkRuleSet) *azurearm.NetworkRuleSetProps {
	if rules == nil {
		return nil
	}

	out := &azurearm.NetworkRuleSetProps{
		DefaultAction:               rules.DefaultAction,
		PublicNetworkAccess:         rules.PublicNetworkAccess,
		TrustedServiceAccessEnabled: rules.TrustedServiceAccessEnabled,
		VirtualNetworkRules:         rules.VirtualNetworkRules,
	}

	for _, rule := range rules.IPRules {
		out.IPRules = append(out.IPRules, azurearm.NetworkIPRule(rule))
	}

	return out
}

const segDRConfigs = "disasterRecoveryConfigs"

// serveDRConfigs answers the geo-DR pairing reads. No pairing is modeled, so
// the list is empty and a named pairing is not found; writes are 501.
// azurerm's queue and topic authorization rule create polls the list to wait
// for replication.
func (h *Handler) serveDRConfigs(w http.ResponseWriter, r *http.Request, sp sbPath) {
	switch {
	case len(sp.segs) == 1:
		list(w, r, func(c *struct{}) any { return c }, func() ([]struct{}, error) {
			_, err := h.sb.GetNamespace(r.Context(), sp.ref())

			return nil, err
		})
	case r.Method == http.MethodGet:
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "disaster recovery config not found: "+strings.Join(sp.segs[1:], "/")))
	default:
		notImplemented(w)
	}
}
