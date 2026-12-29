// Package sts implements the AWS STS query-protocol as a server.Handler.
// Point the real aws-sdk-go-v2 STS client at a Server registered with this
// handler and GetCallerIdentity / AssumeRole / GetSessionToken work against
// cloudemu's configured identity.
//
// The sessions live in the iamdriver.Sessions driver; identity is derived from
// the AccountID and Region the AWS server was configured with. This exists so SDK
// code paths that call sts:GetCallerIdentity or sts:AssumeRole on init succeed
// against cloudemu.
//
// STS shares the AWS query wire shape with EC2, RDS, Redshift, IAM, and the
// other query-protocol handlers (POST + form-encoded body, XML response). To
// keep dispatch unambiguous, this handler's route parses the form body once and
// only claims requests whose Action is one of the known STS operations. Its
// action set (see stsActions) is disjoint from RDS, Redshift, IAM, ELBv2,
// ElastiCache, SNS, and EC2, so no shadowing occurs.
package sts

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// Namespace is the XML namespace for AWS STS responses.
const Namespace = "https://sts.amazonaws.com/doc/2011-06-15/"

// stsActions is the set of Action values this handler recognizes. The route uses
// it to decide whether to claim a request.
var stsActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"GetCallerIdentity":          {},
	"AssumeRole":                 {},
	"GetSessionToken":            {},
	"AssumeRoleWithWebIdentity":  {},
	"AssumeRoleWithSAML":         {},
	"GetFederationToken":         {},
	"GetAccessKeyInfo":           {},
	"DecodeAuthorizationMessage": {},
}

// roleTrustEvaluator is the AWS-specific trust-policy surface AssumeRole uses to
// decide whether the caller may assume a role. It is not part of the portable
// IAM driver, so the handler type-asserts the injected IAM driver for it. When
// the driver does not implement it (or none was wired), AssumeRole stays
// permissive, the standalone behavior for callers that only need init creds.
type roleTrustEvaluator interface {
	EvaluateAssumeRoleTrust(ctx context.Context, roleName, callerPrincipal string) (roleExists, allowed bool)
}

// Handler serves STS query-protocol requests. It carries the account and region
// the AWS server was configured with. When an IAM driver that can evaluate trust
// policies is wired, AssumeRole enforces the target role's trust policy and
// existence.
type Handler struct {
	accountID string
	region    string
	trust     roleTrustEvaluator
	// trustEval evaluates trust policies for the real caller under
	// EnforceAuth. Without it an enforced AssumeRole is refused.
	trustEval iamdriver.TrustEvaluator
	// boundaries evaluates a caller role's permissions boundary on its own,
	// for a trust policy that names the role's ARN.
	boundaries iamdriver.RoleBoundaryEvaluator
	// sessionPolicies evaluates the session policies of a caller that signs
	// with a session.
	sessionPolicies iamdriver.SessionPolicyEvaluator
	// roles resolves the role an AssumeRole-family call will assume, so its
	// stored ARN is the resource the gate authorizes. Nil without IAM.
	roles roleGetter
	// sessions issues the temporary credentials and knows who they act as.
	sessions iamdriver.Sessions
	// identities resolves the caller, also one that signs with a session of
	// this STS.
	identities *awsidentity.Resolver
}

// New returns an STS handler that reports the given accountID and region. Empty
// values fall back to sensible defaults so a well-formed identity is always
// returned. When iam is non-nil and can evaluate trust policies, AssumeRole
// checks the target role's trust policy (and existence); otherwise AssumeRole
// stays permissive. sessions issues the credentials.
func New(accountID, region string, iam iamdriver.IAM, sessions iamdriver.Sessions) *Handler {
	if accountID == "" {
		accountID = defaultAccountID
	}

	if region == "" {
		region = defaultRegion
	}

	h := &Handler{
		accountID: accountID, region: region, sessions: sessions, identities: awsidentity.New(accountID, iam, sessions),
	}
	if te, ok := iam.(roleTrustEvaluator); ok {
		h.trust = te
	}

	if te, ok := iam.(iamdriver.TrustEvaluator); ok {
		h.trustEval = te
	}

	if be, ok := iam.(iamdriver.RoleBoundaryEvaluator); ok {
		h.boundaries = be
	}

	if se, ok := iam.(iamdriver.SessionPolicyEvaluator); ok {
		h.sessionPolicies = se
	}

	if iam != nil {
		h.roles = iam
	}

	return h
}

// SetIdentities replaces the handler's identity resolver with the one the
// other handlers use.
func (h *Handler) SetIdentities(r *awsidentity.Resolver) { h.identities = r }

const (
	defaultAccountID = "000000000000"
	defaultRegion    = "us-east-1"
)

// signingName is the SigV4 signing name of the service.
const signingName = "sts"

// Routes declares STS's query calls.
func (*Handler) Routes() []server.Route {
	routes := server.QueryRoutes(server.QueryAPI{SigningName: signingName, Version: "2011-06-15"}, claimsAction)

	return server.WithCodec(awsquery.Query(Namespace, errorTable()), routes)
}

// claimsAction reports whether a query call that names no service, only
// action, is STS's.
func claimsAction(action string) bool {
	_, ok := stsActions[action]

	return ok
}

// ServeHTTP dispatches on Action. The query normalizer has parsed the form.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Form.Get("Action") {
	case "GetCallerIdentity":
		h.getCallerIdentity(w, r)
	case "AssumeRole":
		h.assumeRole(w, r)
	case "GetSessionToken":
		h.getSessionToken(w, r)
	case "AssumeRoleWithWebIdentity":
		h.assumeRoleWithWebIdentity(w, r)
	case "AssumeRoleWithSAML":
		h.assumeRoleWithSAML(w, r)
	case "GetFederationToken":
		h.getFederationToken(w, r)
	case "GetAccessKeyInfo":
		h.getAccessKeyInfo(w, r)
	case "DecodeAuthorizationMessage":
		h.decodeAuthorizationMessage(w, r)
	default:
		writeErr(w, cerrors.New(cerrors.Unimplemented, "unknown STS action: "+r.Form.Get("Action")))
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
