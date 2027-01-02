package servicebus

import (
	"cmp"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func (h *Handler) serveRuleCollection(w http.ResponseWriter, r *http.Request, sp sbPath, topic, sub string) {
	list(w, r, func(rule *mqdriver.AzureRule) any { return toRuleResource(sp, topic, sub, rule) },
		func() ([]mqdriver.AzureRule, error) {
			return h.sb.ListRules(r.Context(), &mqdriver.AzureSubscriptionRef{Namespace: sp.ref(), Topic: topic, Name: sub})
		})
}

func (h *Handler) serveRule(w http.ResponseWriter, r *http.Request, sp sbPath, topic, sub, name string) {
	ref := &mqdriver.AzureSubscriptionRef{Namespace: sp.ref(), Topic: topic, Name: sub}

	var (
		rule *mqdriver.AzureRule
		err  error
	)

	switch r.Method {
	case http.MethodPut:
		var req createRuleRequest
		if !decodeBody(w, r, &req) {
			return
		}

		rule, err = h.sb.PutRule(r.Context(), ref, name, toRuleSettings(&req.Properties))
	case http.MethodGet:
		rule, err = h.sb.GetRule(r.Context(), ref, name)
	case http.MethodDelete:
		existed, delErr := h.sb.DeleteRule(r.Context(), ref, name)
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

	azurearm.WriteJSON(w, http.StatusOK, toRuleResource(sp, topic, sub, rule))
}

func toRuleResource(sp sbPath, topic, sub string, rule *mqdriver.AzureRule) ruleResource {
	topic, sub = cmp.Or(rule.Topic, topic), cmp.Or(rule.Subscription, sub)

	return ruleResource{
		ID:         nsIDPrefix(sp) + "/topics/" + topic + "/subscriptions/" + sub + "/rules/" + rule.Name,
		Name:       rule.Name,
		Type:       providerName + "/Namespaces/Topics/Subscriptions/Rules",
		Properties: toRuleProperties(&rule.Settings),
	}
}
