package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// authorizer checks a verified caller against its IAM policies.
type authorizer struct {
	iam   iamdriver.IAM
	scope awsauthz.Scope
	clock config.Clock
	// jsonRPC holds the handlers whose operation is named by X-Amz-Target
	// (see jsonRPCServiceByTarget). The header is never read for any other
	// handler, so a forged one cannot steer the authorized action.
	jsonRPC map[server.Handler]bool
	// authnOnly holds the handlers IAM does not govern (the Kubernetes data
	// plane, which has its own RBAC). Signed requests to them are only
	// authenticated.
	authnOnly map[server.Handler]bool
}

func newAuthorizer(d *Drivers, iam iamdriver.IAM, sets *authzSets) *authorizer {
	return &authorizer{iam: iam, scope: serverScope(d), clock: d.Clock, jsonRPC: sets.jsonRPC, authnOnly: sets.authnOnly}
}

// Authorize implements server.Authorizer. The plan is bound to the handler
// that will serve the request, so a request cannot borrow a marker (a Host, a
// path, a target) of one service while being served by another. A request
// without a principal is one a route serves publicly, or authentication is off.
//
// kind is the STS session kind of a temporary credential. A role session is
// strict: its principal is the role, which is evaluated on its policies
// alone, so the root and no-policies bootstrap shortcuts that apply to IAM
// users do not apply. Every session kind is also barred from the STS and IAM
// operations AWS never lets it call (stssrv.Forbids), whatever
// its policies say.
//
// The context it returns carries the evaluation, which a handler with
// resource policies finishes.
func (a *authorizer) Authorize(r *http.Request, c *server.Call) (context.Context, error) {
	ctx := r.Context()

	p, ok := authctx.PrincipalFrom(ctx)
	if !ok {
		return ctx, nil
	}

	plan := a.resolvePlan(probe(r), c.Handler, !unreadable(ctx))

	switch plan.kind { //nolint:exhaustive // the other plans need the policies.
	case planAuthnOnly:
		return ctx, nil
	case planJSONDeny:
		return nil, errAccessDenied(denyMessage(&p, plan.action, "", false))
	}

	kind := sessionKindFrom(ctx)
	if action := plan.forbiddenFor(kind); action != "" {
		return nil, errAccessDenied("User: " + principalARN(&p) + " is not authorized to perform: " + action)
	}

	ev := awsauthz.Evaluation{Principal: p, CondCtx: awsauthz.ConditionContext(r, &p, a.scope, a.clock.Now())}
	awsauthz.MergeContext(ev.CondCtx, plan.cond, iamService(c.Handler))

	strict := kind == iamdriver.SessionRole
	shortcut := !strict && (isAdminPrincipal(&p) || !principalHasPolicies(r, &p, a.iam))

	if msg := a.decide(r, &p, plan, &ev, shortcut); msg != "" {
		return nil, errAccessDenied(msg)
	}

	return awsauthz.WithEvaluation(ctx, &ev), nil
}

func errAccessDenied(msg string) error {
	return cerrors.NewReason(cerrors.PermissionDenied, sigv4.ReasonAccessDenied, msg)
}

// probe returns a copy of r for a Resolver to read. It sees the body and the
// form as routing left them, and the handler still gets its own.
func probe(r *http.Request) *http.Request {
	body := drainBody(r)
	r.Body = io.NopCloser(bytes.NewReader(body))

	out := r.Clone(r.Context())
	out.Body = io.NopCloser(bytes.NewReader(body))

	return out
}

// decide evaluates the plans that depend on the caller's policies. It
// returns a deny message, or "" to allow, and records the ResourcePolicy
// decisions in ev.
func (a *authorizer) decide(r *http.Request, p *authctx.Principal, plan authzPlan, ev *awsauthz.Evaluation, shortcut bool) string {
	var msg string

	switch plan.kind {
	case planChecks:
		ev.Decisions, msg = a.evaluateChecks(r, p, plan.checks, ev.CondCtx, shortcut)
	case planServiceWide:
		msg = a.evaluateServiceWide(r, p, plan.action, ev.CondCtx, shortcut)
	case planUnknownOp, planUnmapped:
		if !shortcut {
			msg = denyMessage(p, plan.action, "", false)
		}
	case planAuthnOnly, planJSONDeny: // decided before the policies are read
	}

	return msg
}

// evaluateChecks evaluates each check against the caller's identity policies.
// It returns the decisions recorded for ResourcePolicy checks, and a deny
// message when a check denies the request.
func (a *authorizer) evaluateChecks(
	r *http.Request, p *authctx.Principal, checks []awsauthz.Check, cctx map[string]string, shortcut bool,
) (decisions map[awsauthz.Check]awsauthz.Decision, denied string) {
	decisions = map[awsauthz.Check]awsauthz.Decision{}

	for _, c := range checks {
		d := awsauthz.Allowed
		if !shortcut {
			d = a.evaluate(r, p, c, cctx)
		}

		switch {
		case d == awsauthz.ExplicitDeny:
			return nil, denyMessage(p, c.Action, messageResource(c), true)
		case d == awsauthz.ImplicitDeny && c.Mode == awsauthz.Required:
			return nil, denyMessage(p, c.Action, messageResource(c), false)
		}

		if c.Mode == awsauthz.ResourcePolicy {
			decisions[c] = d
		}
	}

	return decisions, ""
}

// messageResource is the resource a deny message names for c.
func messageResource(c awsauthz.Check) string {
	if c.MessageResource != "" {
		return c.MessageResource
	}

	return c.Resource
}

// evaluateServiceWide allows the caller only when its policies grant every
// action of the service on every resource. action is "<svc>:*".
func (a *authorizer) evaluateServiceWide(
	r *http.Request, p *authctx.Principal, action string, cctx map[string]string, shortcut bool,
) string {
	if shortcut {
		return ""
	}

	pe, ok := a.iam.(iamdriver.PermissionEvaluator)
	if !ok {
		return denyMessage(p, action, "*", false)
	}

	d := pe.EvaluateServiceWide(r.Context(), p.UserName, strings.TrimSuffix(action, ":*"), cctx)
	if d == iamdriver.DecisionAllowed {
		return ""
	}

	return denyMessage(p, action, "*", d == iamdriver.DecisionExplicitDeny)
}

// evaluate returns the identity decision for one check. An empty Resource is
// evaluated as an unknown resource.
func (a *authorizer) evaluate(r *http.Request, p *authctx.Principal, c awsauthz.Check, cctx map[string]string) awsauthz.Decision {
	if pe, ok := a.iam.(iamdriver.PermissionEvaluator); ok {
		return awsauthz.Decision(pe.EvaluatePermission(r.Context(), iamdriver.EvalRequest{
			Principal: p.UserName, Action: c.Action, Resource: c.Resource, ResourceKnown: c.Resource != "", Context: cctx,
		}))
	}

	resource := c.Resource
	if resource == "" {
		resource = "*"
	}

	if checkPermission(r, p, a.iam, c.Action, resource, cctx) {
		return awsauthz.Allowed
	}

	return awsauthz.ImplicitDeny
}

// checkPermission is the fallback for an IAM driver without the tri-state
// PermissionEvaluator: a plain allow/deny for one action and resource.
func checkPermission(
	r *http.Request, p *authctx.Principal, iamDriver iamdriver.IAM, action, resource string, cctx map[string]string,
) bool {
	if ca, ok := iamDriver.(iamdriver.ContextualAuthorizer); ok {
		allowed, err := ca.CheckPermissionWithContext(r.Context(), p.UserName, action, resource, cctx)
		return err == nil && allowed
	}

	allowed, err := iamDriver.CheckPermission(r.Context(), p.UserName, action, resource)

	return err == nil && allowed
}

// isAdminPrincipal reports whether p is the account-root / bootstrap admin
// identity, which is always allowed (mirroring real IAM, where root has full
// access). A verified long-term key always resolves to a named IAM user, so in
// practice this guards an explicit root identity and the defensive empty-name
// case.
func isAdminPrincipal(p *authctx.Principal) bool {
	return p.UserName == "" || p.UserName == "root" || strings.HasSuffix(p.ARN, ":root")
}

// principalHasPolicies reports whether the IAM driver can see any policies in
// effect for p. When the driver cannot be inspected, or the principal has no
// policies at all, authorization is left unenforced so a freshly created
// key-only user is not locked out before any policy is written.
func principalHasPolicies(r *http.Request, p *authctx.Principal, iamDriver iamdriver.IAM) bool {
	inspector, ok := iamDriver.(iamdriver.PolicyInspector)
	if !ok {
		return false
	}

	return inspector.PrincipalHasPolicies(r.Context(), p.UserName)
}

// denyMessage is the AWS AccessDenied message for action on resource. An
// unknown resource is shown as "*"; with no action (a request the gate could
// not bind to any IAM service) the message names none.
func denyMessage(p *authctx.Principal, action, resource string, explicit bool) string {
	if action == "" {
		return "User: " + principalARN(p) + " is not authorized to perform this request"
	}

	if resource == "" {
		resource = "*"
	}

	msg := "User: " + principalARN(p) + " is not authorized to perform: " + action + " on resource: " + resource

	if explicit {
		return msg + " with an explicit deny in an identity-based policy"
	}

	return msg + " because no identity-based policy allows the " + action + " action"
}

// principalARN returns a stable identifier for the caller in an error message,
// preferring the resolved ARN and falling back to the user name.
func principalARN(p *authctx.Principal) string {
	if p.ARN != "" {
		return p.ARN
	}

	return p.UserName
}
