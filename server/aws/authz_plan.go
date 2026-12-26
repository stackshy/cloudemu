package aws

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// serviceCloudTrail is the IAM service prefix of CloudTrail.
const serviceCloudTrail = "cloudtrail"

// servicePrefix is the shape of an IAM service prefix ("s3",
// "resource-explorer-2"). A service-wide plan is only built for a name of
// this shape, so an empty or malformed IAMService can never be evaluated as
// a wildcard.
var servicePrefix = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// planKind is how one request is authorized, chosen from the handler that will
// serve it.
type planKind int

const (
	// planChecks: the handler (or the target of a JSON-RPC route) named the IAM checks.
	planChecks planKind = iota
	// planUnknownOp: the handler cannot name the operation and will answer
	// with an error, so only unrestricted callers are let through to it.
	planUnknownOp
	// planJSONDeny: a JSON-RPC target that names no operation.
	planJSONDeny
	// planServiceWide: a handler that only names its IAM service. Only a
	// grant covering every action of the service allows it.
	planServiceWide
	// planAuthnOnly: a handler IAM does not govern.
	planAuthnOnly
	// planUnmapped: anything else, including a request whose query string or
	// form body does not parse. Fails closed for restricted callers.
	planUnmapped
)

// authzPlan is the resolved authorization for one request.
type authzPlan struct {
	kind   planKind
	checks []awsauthz.Check
	// cond holds the service condition keys a ContextResolver returned.
	cond map[string]string
	// action names the operation in a deny message for the plans without
	// checks (the service-wide action for planServiceWide).
	action string
}

// resolvePlan picks the plan from the handler that will serve probe and the
// route that picked it. parsed=false means the request did not parse.
func (a *authorizer) resolvePlan(probe *http.Request, route *server.Route, h server.Handler, parsed bool) authzPlan {
	if !parsed {
		return authzPlan{kind: planUnmapped}
	}

	if plan, ok := a.resolverPlan(probe, h); ok {
		return plan
	}

	if svc := iamService(h); servicePrefix.MatchString(svc) {
		// Only a route that matched on X-Amz-Target reads it, so a forged
		// header cannot steer the action authorized for any other route.
		if route.Match.TargetPrefix != "" {
			return jsonRPCPlan(probe, route, svc)
		}

		return authzPlan{kind: planServiceWide, action: svc + ":*"}
	}

	if a.authnOnly[h] {
		return authzPlan{kind: planAuthnOnly}
	}

	return authzPlan{kind: planUnmapped}
}

// resolverPlan is the plan of a handler that names its own checks (a
// Resolver, or a ContextResolver that also returns condition keys). ok=false
// when h is neither.
func (a *authorizer) resolverPlan(probe *http.Request, h server.Handler) (authzPlan, bool) {
	var (
		checks []awsauthz.Check
		cond   map[string]string
		known  bool
	)

	switch res := h.(type) {
	case awsauthz.ContextResolver:
		checks, cond, known = res.IAMChecksWithContext(probe, a.scope)
	case awsauthz.Resolver:
		checks, known = res.IAMChecks(probe, a.scope)
	default:
		return authzPlan{}, false
	}

	if !known {
		return authzPlan{kind: planUnknownOp, action: iamService(h) + ":" + rawOperation(probe)}, true
	}

	return authzPlan{kind: planChecks, checks: checks, cond: cond}, true
}

// jsonRPCPlan binds a JSON-RPC request to its action: the IAM service of the
// handler its route picked, and the operation that follows the route's target
// prefix. A target that names no operation fails closed. The resource is
// unknown: a JSON-RPC handler that can name its resources does so as a
// Resolver.
func jsonRPCPlan(probe *http.Request, route *server.Route, service string) authzPlan {
	op := strings.TrimPrefix(probe.Header.Get("X-Amz-Target"), route.Match.TargetPrefix)
	action := service + ":" + op

	if op == "" || strings.Contains(op, ".") {
		return authzPlan{kind: planJSONDeny, action: action}
	}

	return authzPlan{kind: planChecks, checks: awsauthz.Single(action, "")}
}

// forbiddenFor returns the first action of the plan that a credential of kind
// may never perform, or "".
func (p authzPlan) forbiddenFor(kind iamdriver.SessionKind) string {
	if kind == iamdriver.SessionNone {
		return ""
	}

	for _, c := range p.checks {
		if stssrv.Forbids(kind, c.Action) {
			return c.Action
		}
	}

	if p.action != "" && stssrv.Forbids(kind, p.action) {
		return p.action
	}

	return ""
}

// iamService returns the IAM service prefix a handler declares, or "".
func iamService(h server.Handler) string {
	if n, ok := h.(awsauthz.ServiceNamer); ok {
		return n.IAMService()
	}

	return ""
}

// rawOperation names, for the deny message only, an operation the handler
// cannot name: the form Action of a query request, else the operation in
// X-Amz-Target of a JSON-RPC one. It never decides the authorization.
func rawOperation(probe *http.Request) string {
	if probe.Form != nil {
		if a := probe.Form.Get("Action"); a != "" {
			return a
		}
	}

	target := probe.Header.Get("X-Amz-Target")
	if op := target[strings.LastIndexByte(target, '.')+1:]; op != "" {
		return op
	}

	return "UnknownOperation"
}
