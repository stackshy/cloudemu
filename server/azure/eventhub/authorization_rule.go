package eventhub

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

// authTarget is the owner of a set of authorization rules, a namespace or an
// event hub, with the ARM id prefix and resource type its rules report.
type authTarget struct {
	owner    driver.RuleOwner
	idPrefix string
	typeStr  string
}

func namespaceRules(ep ehPath) *authTarget {
	return &authTarget{
		owner:    driver.RuleOwner{Namespace: ep.ref()},
		idPrefix: nsIDPrefix(ep),
		typeStr:  providerName + "/Namespaces/AuthorizationRules",
	}
}

func eventHubRules(ep ehPath, eh string) *authTarget {
	return &authTarget{
		owner:    driver.RuleOwner{Namespace: ep.ref(), Hub: eh},
		idPrefix: eventHubIDPrefix(ep, eh),
		typeStr:  providerName + "/Namespaces/EventHubs/AuthorizationRules",
	}
}

// authRuleDispatch routes .../authorizationRules[/{name}[/{action}]]. rest is
// the path after "authorizationRules"; tgt says whose rules they are.
func (h *Handler) authRuleDispatch(w http.ResponseWriter, r *http.Request, rest []string, tgt *authTarget) {
	switch {
	case len(rest) == 0:
		h.listAuthRules(w, r, tgt)
	case len(rest) == 1:
		h.serveAuthRuleItem(w, r, tgt, rest[0])
	case len(rest) == namePairLen && eq(rest[1], actionKeys):
		h.listKeys(w, r, tgt, rest[0])
	case len(rest) == namePairLen && eq(rest[1], actionRegen):
		h.regenerateKeys(w, r, tgt, rest[0])
	default:
		notImplemented(w)
	}
}

func (h *Handler) serveAuthRuleItem(w http.ResponseWriter, r *http.Request, tgt *authTarget, name string) {
	switch r.Method {
	case http.MethodPut:
		h.createAuthRule(w, r, tgt, name)
	case http.MethodGet:
		h.getAuthRule(w, r, tgt, name)
	case http.MethodDelete:
		existed, err := h.hubs.DeleteAuthorizationRule(r.Context(), tgt.owner, name)
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createAuthRule(w http.ResponseWriter, r *http.Request, tgt *authTarget, name string) {
	var req createAuthRuleRequest
	if !decodeBody(w, r, &req) {
		return
	}

	rule, err := h.hubs.CreateOrUpdateAuthorizationRule(r.Context(), tgt.owner, name, req.Properties.Rights)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toAuthRuleResource(tgt, rule))
}

func (h *Handler) getAuthRule(w http.ResponseWriter, r *http.Request, tgt *authTarget, name string) {
	rule, err := h.hubs.GetAuthorizationRule(r.Context(), tgt.owner, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toAuthRuleResource(tgt, rule))
}

func (h *Handler) listAuthRules(w http.ResponseWriter, r *http.Request, tgt *authTarget) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	rules, err := h.hubs.ListAuthorizationRules(r.Context(), tgt.owner)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]any, 0, len(rules))
	for i := range rules {
		out = append(out, toAuthRuleResource(tgt, &rules[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, out))
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, tgt *authTarget, name string) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	keys, err := h.hubs.ListKeys(r.Context(), tgt.owner, name)
	writeKeys(w, keys, err)
}

func (h *Handler) regenerateKeys(w http.ResponseWriter, r *http.Request, tgt *authTarget, name string) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var req regenerateKeysRequest
	if !decodeBody(w, r, &req) {
		return
	}

	keys, err := h.hubs.RegenerateKeys(r.Context(), tgt.owner, name, req.KeyType, req.Key)
	writeKeys(w, keys, err)
}

func toAuthRuleResource(tgt *authTarget, rule *driver.AuthorizationRule) authRuleResource {
	return authRuleResource{
		ID:         tgt.idPrefix + "/authorizationRules/" + rule.Name,
		Name:       rule.Name,
		Type:       tgt.typeStr,
		Properties: authRuleProperties{Rights: rule.Rights},
	}
}

func writeKeys(w http.ResponseWriter, keys *driver.AccessKeys, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, accessKeys{
		KeyName:                   keys.KeyName,
		PrimaryKey:                keys.PrimaryKey,
		SecondaryKey:              keys.SecondaryKey,
		PrimaryConnectionString:   keys.PrimaryConnectionString,
		SecondaryConnectionString: keys.SecondaryConnectionString,
	})
}
