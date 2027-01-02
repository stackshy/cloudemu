package servicebus

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// authTarget is what a set of authorization rules belongs to, at namespace,
// queue or topic scope. It carries the ARM id prefix and resource type so one
// set of handlers serves every scope. nsPrefix is the id of the namespace, under
// which a queue or topic rule takes the entity name the provider stored.
type authTarget struct {
	scope    mqdriver.AzureAuthorizationScope
	idPrefix string
	nsPrefix string
	typeStr  string
}

func nsIDPrefix(sp sbPath) string {
	return azurearm.BuildResourceID(sp.sub, sp.rg, providerName, resourceType, sp.namespace)
}

// serveAuthRule dispatches the namespace-level .../authorizationRules subtree.
func (h *Handler) serveAuthRule(w http.ResponseWriter, r *http.Request, sp sbPath) {
	h.authRuleDispatch(w, r, sp.segs[1:], &authTarget{
		scope:    mqdriver.AzureAuthorizationScope{Namespace: sp.ref()},
		idPrefix: nsIDPrefix(sp),
		typeStr:  providerName + "/Namespaces/AuthorizationRules",
	})
}

// authRuleDispatch routes .../authorizationRules[/{name}[/{action}]]. rest is
// the path after "authorizationRules".
func (h *Handler) authRuleDispatch(w http.ResponseWriter, r *http.Request, rest []string, tgt *authTarget) {
	switch {
	case len(rest) == 0:
		list(w, r, func(rule *mqdriver.AzureAuthorizationRule) any { return toAuthRuleResource(tgt, rule) },
			func() ([]mqdriver.AzureAuthorizationRule, error) {
				return h.sb.ListAuthorizationRules(r.Context(), &tgt.scope)
			})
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
	var (
		rule *mqdriver.AzureAuthorizationRule
		err  error
	)

	switch r.Method {
	case http.MethodPut:
		var req createAuthRuleRequest
		if !decodeBody(w, r, &req) {
			return
		}

		rule, err = h.sb.PutAuthorizationRule(r.Context(), &tgt.scope, name, req.Properties.Rights)
	case http.MethodGet:
		rule, err = h.sb.GetAuthorizationRule(r.Context(), &tgt.scope, name)
	case http.MethodDelete:
		existed, delErr := h.sb.DeleteAuthorizationRule(r.Context(), &tgt.scope, name)
		writeDeleted(w, existed, delErr)

		return
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toAuthRuleResource(tgt, rule))
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, tgt *authTarget, name string) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	rule, err := h.sb.GetAuthorizationRule(r.Context(), &tgt.scope, name)
	writeKeys(w, tgt, rule, err)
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

	rule, err := h.sb.RegenerateAuthorizationKey(r.Context(), &tgt.scope, name, req.KeyType, req.Key)
	writeKeys(w, tgt, rule, err)
}

func toAuthRuleResource(tgt *authTarget, rule *mqdriver.AzureAuthorizationRule) authRuleResource {
	prefix := tgt.idPrefix

	switch {
	case rule.Queue != "" && tgt.nsPrefix != "":
		prefix = tgt.nsPrefix + "/queues/" + rule.Queue
	case rule.Topic != "" && tgt.nsPrefix != "":
		prefix = tgt.nsPrefix + "/topics/" + rule.Topic
	}

	return authRuleResource{
		ID:         prefix + "/authorizationRules/" + rule.Name,
		Name:       rule.Name,
		Type:       tgt.typeStr,
		Location:   rule.Location,
		Properties: authRuleProperties{Rights: rule.Rights},
	}
}

func writeKeys(w http.ResponseWriter, tgt *authTarget, rule *mqdriver.AzureAuthorizationRule, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, accessKeys{
		KeyName:                   rule.Name,
		PrimaryKey:                rule.PrimaryKey,
		SecondaryKey:              rule.SecondaryKey,
		PrimaryConnectionString:   connectionString(&tgt.scope, rule.Name, rule.PrimaryKey),
		SecondaryConnectionString: connectionString(&tgt.scope, rule.Name, rule.SecondaryKey),
	})
}

func connectionString(scope *mqdriver.AzureAuthorizationScope, ruleName, key string) string {
	cs := "Endpoint=sb://" + scope.Namespace.Name + sbHost + "/;SharedAccessKeyName=" + ruleName +
		";SharedAccessKey=" + key

	if entity := scope.Queue + scope.Topic; entity != "" {
		cs += ";EntityPath=" + entity
	}

	return cs
}
