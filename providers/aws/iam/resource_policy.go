package iam

import (
	"context"
	"encoding/json"
	"strings"
)

// resourcePolicyStatement is one statement of a resource-based policy (an SQS
// queue policy, for example): an identity statement plus its Principal.
type resourcePolicyStatement struct {
	policyStatement
	Principal any `json:"Principal"`
}

type resourcePolicyDoc struct {
	Statement []resourcePolicyStatement `json:"Statement"`
}

// servicePrincipalCaller is the identity of an AWS service calling on its own
// behalf (for example sns.amazonaws.com delivering to a queue).
type servicePrincipalCaller struct {
	service string
}

// matches reports whether a Principal entry names this service caller. Only "*"
// and a Service entry naming the same service match: an account or role ARN
// covers IAM identities, never a service principal.
func (c servicePrincipalCaller) matches(typ, entry string) bool {
	if entry == "*" && (typ == "" || typ == "AWS") {
		return true
	}

	return strings.EqualFold(typ, "Service") && strings.EqualFold(entry, c.service)
}

// EvaluateServicePolicy evaluates a resource-based policy document for a call
// made by an AWS service principal (such as "sns.amazonaws.com") and returns
// whether any statement allows it and whether any denies it. A malformed
// document allows nothing. The caller adds condition keys such as aws:SourceArn
// in cctx.
func (*Mock) EvaluateServicePolicy(
	_ context.Context, policy, service, action, resource string, cctx map[string]string,
) (allow, deny bool) {
	var doc resourcePolicyDoc
	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		return false, false
	}

	caller := servicePrincipalCaller{service: service}
	cc := ConditionContext{
		"aws:PrincipalServiceName":  service,
		"aws:PrincipalIsAWSService": "true",
	}

	for k, v := range cctx {
		cc[k] = v
	}

	for i := range doc.Statement {
		st := &doc.Statement[i]

		if !st.actionMatches(action) || !st.resourceMatches(resource) ||
			!principalMatches(st.Principal, caller.matches) || !evaluateConditions(st.Condition, cc) {
			continue
		}

		switch {
		case strings.EqualFold(st.Effect, "Deny"):
			deny = true
		case strings.EqualFold(st.Effect, "Allow"):
			allow = true
		}
	}

	return allow, deny
}
