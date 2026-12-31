package ec2

import (
	"encoding/xml"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// revokeRules removes rules from the group and answers with the ones it did
// not have.
func (h *Handler) revokeRules(w http.ResponseWriter, r *http.Request, spec *ruleApply, groupID string, rules []netdriver.SecurityRule) {
	var (
		unknown []netdriver.SecurityRule
		err     error
	)

	if rv, ok := h.vpc.(netdriver.SecurityGroupRuleRevoker); ok {
		unknown, err = rv.RevokeSecurityGroupRules(r.Context(), groupID, spec.egress, rules)
	} else {
		for i := 0; i < len(rules) && err == nil; i++ {
			err = spec.apply(r.Context(), groupID, rules[i])
		}
	}

	if err != nil {
		writeSGErr(w, err)
		return
	}

	h.writeRevokeResponse(w, spec, unknown)
}

// revokeRulesByID revokes the rules of the SecurityGroupRuleId.N form.
func (h *Handler) revokeRulesByID(
	w http.ResponseWriter, r *http.Request, modifier netdriver.SecurityGroupRuleModifier, spec *ruleApply, groupID string, ids []string,
) {
	unknown, err := modifier.RevokeSecurityGroupRulesByID(r.Context(), groupID, spec.egress, ids)
	if err != nil {
		writeSGRuleErr(w, err)
		return
	}

	h.writeRevokeResponse(w, spec, unknown)
}

func (h *Handler) writeRevokeResponse(w http.ResponseWriter, spec *ruleApply, unknown []netdriver.SecurityRule) {
	awsquery.WriteXMLResponse(w, revokeSecurityGroupResponseXML{
		XMLName:              xml.Name{Local: spec.responseName},
		Xmlns:                awsquery.Namespace,
		RequestID:            awsquery.RequestID,
		Return:               true,
		UnknownIPPermissions: h.toIPPermissionXMLs(unknown),
	})
}
