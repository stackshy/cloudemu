package eventbridge

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

type listRuleNamesByTargetRequest struct {
	TargetArn    string `json:"TargetArn"`
	EventBusName string `json:"EventBusName"`
	Limit        int    `json:"Limit"`
	NextToken    string `json:"NextToken"`
}

type listRuleNamesByTargetResponse struct {
	RuleNames []string `json:"RuleNames"`
	NextToken string   `json:"NextToken,omitempty"`
}

// listRuleNamesByTarget returns the names of the rules on a bus that route to a
// given target ARN.
func (h *Handler) listRuleNamesByTarget(w http.ResponseWriter, r *http.Request) {
	var req listRuleNamesByTargetRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	finder, ok := h.bus.(ebdriver.TargetRuleFinder)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "listing rules by target is not supported"))
		return
	}

	names, err := finder.ListRuleNamesByTarget(r.Context(), busName(req.EventBusName), req.TargetArn)
	if err != nil {
		writeErr(w, err)
		return
	}

	names, nextToken := paginateByCursor(names, req.NextToken, req.Limit, func(s string) string { return s })

	wire.WriteJSON(w, listRuleNamesByTargetResponse{RuleNames: names, NextToken: nextToken})
}
