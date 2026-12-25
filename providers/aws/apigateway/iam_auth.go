package apigateway

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
)

var _ driver.InvokeAuthorizer = (*Mock)(nil)

// SigV4 and IAM error codes with their own gateway response type; every other
// code is an invalid signature.
const (
	codeMissingToken = "MissingAuthenticationToken"
	codeExpiredToken = "ExpiredToken"
	codeAccessDenied = "AccessDenied"
)

// InvokeAuthorization reports how the method req routes to is authorized. The
// ARN carries the verb and path as routing matches them, so another spelling of
// the same request ("get", "/pets/") is authorized as the same resource.
//
//cloudemu:nointercept a routing lookup before the intercepted Invoke; no AWS operation
func (m *Mock) InvokeAuthorization(req *driver.ProxyRequest) (authorizationType, methodARN string, ok bool) {
	route, ok := m.resolve(req)
	if !ok {
		return "", "", false
	}

	return route.method.AuthorizationType, m.methodARN(&driver.ProxyRequest{
		RestAPIID: req.RestAPIID, StageName: req.StageName,
		HTTPMethod: normalizeMethod(req.HTTPMethod), Path: strings.Trim(req.Path, "/"),
	}), true
}

// authFailureResponse is the gateway response for a refused AWS_IAM call.
func (m *Mock) authFailureResponse(req *driver.ProxyRequest, route *resolvedRoute, reqID string) *driver.ProxyResponse {
	switch req.AuthFailure.Code {
	case codeMissingToken:
		return m.gatewayResponse(route, req, reqID, respMissingToken, msgMissingToken)
	case codeExpiredToken:
		return m.gatewayResponse(route, req, reqID, respExpiredToken, req.AuthFailure.Message)
	case codeAccessDenied:
		return m.gatewayResponse(route, req, reqID, respAccessDenied, req.AuthFailure.Message)
	default:
		return m.gatewayResponse(route, req, reqID, respBadSignature, req.AuthFailure.Message)
	}
}
