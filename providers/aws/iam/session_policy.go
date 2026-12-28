package iam

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

var _ driver.SessionPolicyEvaluator = (*Mock)(nil)

// EvaluateSessionPolicy implements driver.SessionPolicyEvaluator. A managed
// policy is read when the request comes in, so a change of it counts for a
// session that is already running. An ARN no policy has grants nothing.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no IAM operation
func (m *Mock) EvaluateSessionPolicy(_ context.Context, req *driver.SessionPolicyRequest) driver.Decision {
	if req.Policy == "" && req.PolicyARNs == "" {
		return driver.DecisionAllowed
	}

	arns := map[string]bool{}

	for _, arn := range strings.Fields(req.PolicyARNs) {
		m.ensureAWSManagedPolicy(arn)

		arns[arn] = true
	}

	m.mu.RLock()
	docs := m.managedDocsLocked(arns)
	m.mu.RUnlock()

	if req.Policy != "" {
		docs = append(docs, req.Policy)
	}

	q := evalRequest{action: req.Action, resource: req.Resource, service: req.Service, cctx: ConditionContext(req.Context)}

	mode := evalUnknownResource

	switch {
	case req.Service != "":
		if !isServicePrefix(req.Service) {
			return driver.DecisionImplicitDeny
		}

		mode = evalServiceWide
	case req.ResourceKnown:
		mode = evalKnownResource
	}

	return driver.Decision(decideWith(docs, q, mode))
}
