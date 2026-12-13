package wafv2

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

const policyVersion = "2012-10-17"

// ruleGroupARNPattern matches a WAFv2 rule group ARN:
// arn:aws:wafv2:<region>:<account>:(regional|global)/rulegroup/<name>/<id>.
var ruleGroupARNPattern = regexp.MustCompile(
	`^arn:aws:wafv2:([a-z0-9-]+):(\d{12}):(regional|global)/rulegroup/[\w\-]+/[\w\-]+$`)

func requiredPolicyActions() []string {
	return []string{"wafv2:CreateWebACL", "wafv2:UpdateWebACL", "wafv2:PutFirewallManagerRuleGroups"}
}

const (
	globalScopeWord      = "global"
	optionalPolicyAction = "wafv2:GetRuleGroup"
)

func invalidPolicy(format string, args ...any) error {
	return &driver.APIError{Exception: driver.ExInvalidPermissionPolicy, Err: errors.Newf(errors.InvalidArgument, format, args...)}
}

// validateRuleGroupARN checks the ARN is a rule group ARN owned by this account
// in this region (global rule groups live in us-east-1). The account check is
// inferred: the API only lets the rule group's owner attach a policy.
func (m *Mock) validateRuleGroupARN(arn string) error {
	sub := ruleGroupARNPattern.FindStringSubmatch(arn)
	if sub == nil {
		return invalidParameter("ResourceArn %q is not a valid rule group ARN", arn)
	}

	wantRegion := m.opts.Region
	if sub[3] == globalScopeWord {
		wantRegion = cloudFrontARNRegion
	}

	if sub[1] != wantRegion {
		return invalidParameter("rule group ARN region %q must be %q", sub[1], wantRegion)
	}

	if sub[2] != m.opts.AccountID {
		return invalidParameter("rule group ARN account %q does not match the caller's account", sub[2])
	}

	return nil
}

// stringOrList decodes a JSON string or array of strings.
func stringOrList(raw json.RawMessage) ([]string, bool) {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}, true
	}

	var many []string

	if json.Unmarshal(raw, &many) == nil {
		return many, true
	}

	return nil, false
}

func validPrincipal(raw json.RawMessage) bool {
	if _, ok := stringOrList(raw); ok {
		return true
	}

	var obj struct {
		AWS json.RawMessage `json:"AWS"`
	}

	if json.Unmarshal(raw, &obj) != nil || len(obj.AWS) == 0 {
		return false
	}

	_, ok := stringOrList(obj.AWS)

	return ok
}

func validateStatementActions(raw json.RawMessage) error {
	actions, ok := stringOrList(raw)
	if !ok {
		return invalidPolicy("Action must be a string or list of strings")
	}

	seen := map[string]bool{}

	for _, a := range actions {
		if a != optionalPolicyAction && !contains(requiredPolicyActions(), a) {
			return invalidPolicy("action %q is not allowed; only %s, and optionally %s",
				a, strings.Join(requiredPolicyActions(), ", "), optionalPolicyAction)
		}

		seen[a] = true
	}

	for _, req := range requiredPolicyActions() {
		if !seen[req] {
			return invalidPolicy("policy must specify %s", req)
		}
	}

	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}

	return false
}

func validateStatement(raw json.RawMessage) error {
	var st map[string]json.RawMessage
	if json.Unmarshal(raw, &st) != nil {
		return invalidPolicy("Statement entries must be objects")
	}

	for _, banned := range []string{"Resource", "NotResource", "NotAction", "NotPrincipal"} {
		if _, ok := st[banned]; ok {
			return invalidPolicy("policy must not include %s", banned)
		}
	}

	var effect string
	if json.Unmarshal(st["Effect"], &effect) != nil || effect != "Allow" {
		return invalidPolicy("Effect must be Allow")
	}

	if p, ok := st["Principal"]; !ok || !validPrincipal(p) {
		return invalidPolicy("policy must include a valid Principal")
	}

	act, ok := st["Action"]
	if !ok {
		return invalidPolicy("policy must include Action")
	}

	return validateStatementActions(act)
}

// validatePermissionPolicy enforces the PutPermissionPolicy policy rules.
func validatePermissionPolicy(policy string) error {
	var doc struct {
		Version   string          `json:"Version"`
		Statement json.RawMessage `json:"Statement"`
	}

	if json.Unmarshal([]byte(policy), &doc) != nil {
		return invalidPolicy("policy is not valid JSON")
	}

	if doc.Version != policyVersion {
		return invalidPolicy("policy Version must be %s", policyVersion)
	}

	var stmts []json.RawMessage
	if json.Unmarshal(doc.Statement, &stmts) != nil {
		stmts = []json.RawMessage{doc.Statement}
	}

	if len(stmts) == 0 || len(doc.Statement) == 0 {
		return invalidPolicy("policy must contain a Statement")
	}

	for _, s := range stmts {
		if err := validateStatement(s); err != nil {
			return err
		}
	}

	return nil
}
