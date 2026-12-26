// Package cloudfront implements the AWS CloudFront REST/XML protocol (API
// version 2020-05-31) as a server.Handler. Point the real aws-sdk-go-v2
// CloudFront client, the aws CLI, or Terraform's aws_cloudfront_distribution at
// a Server registered with this handler and the distribution control plane works
// against the cloudfront driver.
//
// CloudFront is a REST/XML service rooted at /2020-05-31/distribution and
// /2020-05-31/tagging. Its path space is disjoint from every other AWS handler,
// but it must register before the permissive S3 REST fallback so its URLs aren't
// swallowed.
//
// Coverage (2020-05-31 REST):
//
//	POST   /2020-05-31/distribution[?WithTags]          CreateDistribution[WithTags]
//	GET    /2020-05-31/distribution                     ListDistributions
//	GET    /2020-05-31/distribution/{Id}                GetDistribution
//	DELETE /2020-05-31/distribution/{Id}                DeleteDistribution (If-Match)
//	GET    /2020-05-31/distribution/{Id}/config         GetDistributionConfig
//	PUT    /2020-05-31/distribution/{Id}/config         UpdateDistribution (If-Match)
//	POST   /2020-05-31/distribution/{Id}/invalidation   CreateInvalidation
//	GET    /2020-05-31/distribution/{Id}/invalidation   ListInvalidations
//	GET    /2020-05-31/distribution/{Id}/invalidation/{InvId}   GetInvalidation
//	POST   /2020-05-31/origin-access-control            CreateOriginAccessControl
//	GET    /2020-05-31/origin-access-control            ListOriginAccessControls (Marker, MaxItems)
//	GET    /2020-05-31/origin-access-control/{Id}       GetOriginAccessControl
//	DELETE /2020-05-31/origin-access-control/{Id}       DeleteOriginAccessControl (If-Match)
//	GET    /2020-05-31/origin-access-control/{Id}/config   GetOriginAccessControlConfig
//	PUT    /2020-05-31/origin-access-control/{Id}/config   UpdateOriginAccessControl (If-Match)
//	POST   /2020-05-31/cache-policy                     CreateCachePolicy
//	GET    /2020-05-31/cache-policy                     ListCachePolicies (Marker, MaxItems, Type)
//	GET    /2020-05-31/cache-policy/{Id}                GetCachePolicy
//	DELETE /2020-05-31/cache-policy/{Id}                DeleteCachePolicy (If-Match)
//	GET    /2020-05-31/cache-policy/{Id}/config         GetCachePolicyConfig
//	PUT    /2020-05-31/cache-policy/{Id}                UpdateCachePolicy (If-Match)
//
// The origin-request-policy and response-headers-policy paths serve the same
// six operations for OriginRequestPolicy and ResponseHeadersPolicy.
//
// Origin access identities (/origin-access-identity/cloudfront), public keys
// (/public-key) and key groups (/key-group) serve Create, List, Get, GetConfig,
// Update and Delete; an identity or public key updates on /{Id}/config and a
// key group on /{Id}. CloudFront Functions:
//
//	POST   /2020-05-31/function                         CreateFunction
//	GET    /2020-05-31/function                         ListFunctions (Stage, Marker, MaxItems)
//	GET    /2020-05-31/function/{Name}                  GetFunction (Stage), the code
//	PUT    /2020-05-31/function/{Name}                  UpdateFunction (If-Match)
//	DELETE /2020-05-31/function/{Name}                  DeleteFunction (If-Match)
//	GET    /2020-05-31/function/{Name}/describe         DescribeFunction (Stage)
//	POST   /2020-05-31/function/{Name}/publish          PublishFunction (If-Match)
//	POST   /2020-05-31/function/{Name}/test             TestFunction (always TestFunctionFailed: no JS engine)
//
// GET /2020-05-31/distributionsBy{CachePolicyId,OriginRequestPolicyId,
// ResponseHeadersPolicyId,KeyGroupId}/{Id} lists the distributions that
// reference a policy or key group.
//
//	GET    /2020-05-31/tagging?Resource=<arn>           ListTagsForResource
//	POST   /2020-05-31/tagging?Operation=Tag&Resource=<arn>     TagResource
//	POST   /2020-05-31/tagging?Operation=Untag&Resource=<arn>   UntagResource
package cloudfront

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// apiPrefix roots the CloudFront 2020-05-31 REST API.
const apiPrefix = "/2020-05-31"

// distPrefix roots every CloudFront distribution REST URL.
const distPrefix = "/2020-05-31/distribution"

// taggingPrefix roots the CloudFront tagging API.
const taggingPrefix = "/2020-05-31/tagging"

// configSeg and invalidationSeg are the sub-resource path segments under a
// distribution.
const (
	configSeg       = "config"
	invalidationSeg = "invalidation"
)

// Handler serves CloudFront REST requests against a cloudfront driver.
type Handler struct {
	cf cfdriver.CloudFront
	// accountID is the account this handler serves; a tagging ARN of another
	// account names no resource here. Empty skips that check.
	accountID string
}

// Option configures a Handler.
type Option func(*Handler)

// WithAccount sets the account this handler serves.
func WithAccount(accountID string) Option {
	return func(h *Handler) { h.accountID = accountID }
}

// New returns a CloudFront handler backed by d.
func New(d cfdriver.CloudFront, opts ...Option) *Handler {
	h := &Handler{cf: d}
	for _, o := range opts {
		o(h)
	}

	return h
}

// Matches claims CloudFront's own REST path space, which is disjoint from every
// other AWS handler. Registered before the S3 REST fallback so those paths aren't
// swallowed by the catch-all.
func (*Handler) Matches(r *http.Request) bool {
	return claimsRequest(r)
}

// Routes declares the CloudFront REST API, every path under its version
// prefix.
func (*Handler) Routes() []server.Route {
	return []server.Route{
		{Service: serviceName, Match: server.Match{PathPrefix: apiPrefix + "/"}, Owns: claimsRequest},
	}
}

// claimsRequest reports whether r is a request this handler serves.
func claimsRequest(r *http.Request) bool {
	p := r.URL.Path

	if _, _, ok := policySpecFor(p); ok {
		return true
	}

	if _, _, ok := entitySpecFor(p); ok || isFunctionPath(p) {
		return true
	}

	if _, _, ok := refListPath(p); ok {
		return true
	}

	return p == distPrefix || p == oacPrefix || strings.HasPrefix(p, oacPrefix+"/") ||
		strings.HasPrefix(p, distPrefix+"/") ||
		p == taggingPrefix ||
		strings.HasPrefix(p, taggingPrefix+"/")
}

// ServeHTTP runs the operation classify names, or writes the error of a
// request it cannot name.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op, a := classify(r)

	switch op {
	case opCreateDistribution:
		h.createDistribution(w, r)
	case opCreateDistributionWithTags:
		h.createDistributionWithTags(w, r)
	case opListDistributions:
		h.listDistributions(w, r)
	case opGetDistribution:
		h.getDistribution(w, r, a.id)
	case opDeleteDistribution:
		h.deleteDistribution(w, r, a.id)
	case opGetDistributionConfig:
		h.getDistributionConfig(w, r, a.id)
	case opUpdateDistribution:
		h.updateDistribution(w, r, a.id)
	default:
		if !h.serveSubOp(w, r, op, &a) {
			writeUnknown(w, &a)
		}
	}
}

// serveSubOp runs op when it is an invalidation or tagging operation.
func (h *Handler) serveSubOp(w http.ResponseWriter, r *http.Request, op opID, a *opArgs) bool {
	switch op {
	case opCreateInvalidation:
		h.createInvalidation(w, r, a.id)
	case opListInvalidations:
		h.listInvalidations(w, r, a.id)
	case opGetInvalidation:
		h.getInvalidation(w, r, a.id, a.invalidationID)
	case opListTagsForResource, opTagResource, opUntagResource:
		h.serveTagging(w, r, op, a)
	default:
		return h.serveOAC(w, r, op, a.id)
	}

	return true
}

// serveOAC runs op when it is an origin access control operation.
func (h *Handler) serveOAC(w http.ResponseWriter, r *http.Request, op opID, id string) bool {
	switch op {
	case opCreateOriginAccessControl:
		h.createOriginAccessControl(w, r)
	case opListOriginAccessControls:
		h.listOriginAccessControls(w, r)
	case opGetOriginAccessControl:
		h.getOriginAccessControl(w, r, id)
	case opGetOriginAccessControlConfig:
		h.getOriginAccessControlConfig(w, r, id)
	case opUpdateOriginAccessControl:
		h.updateOriginAccessControl(w, r, id)
	case opDeleteOriginAccessControl:
		h.deleteOriginAccessControl(w, r, id)
	default:
		return h.servePolicy(w, r, op, id) || h.serveEntity(w, r, op, id) || h.serveFunction(w, r, op, id) ||
			h.serveRefList(w, r, op, id)
	}

	return true
}

// writeUnknown writes the error of a request classify cannot name. None of
// these branches reads or changes state.
func writeUnknown(w http.ResponseWriter, a *opArgs) {
	switch a.fail {
	case failPath:
		writeErr(w, cerrors.New(cerrors.NotFound, "the specified resource does not exist"))
	case failTagging:
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "unsupported tagging operation"))
	case failMethod:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, codeMethodNotAllowed, "method not allowed"))
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return serviceName }

// WriteAccessDenied writes the 403 this service returns when IAM denies a
// call, in its own XML error shape.
func (*Handler) WriteAccessDenied(w http.ResponseWriter, _ *http.Request, msg string) {
	writeErr(w, cerrors.New(cerrors.PermissionDenied, msg))
}
