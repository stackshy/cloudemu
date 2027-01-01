package apigateway

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
)

const (
	authTypeIAM  = "AWS_IAM"
	actionInvoke = "execute-api:Invoke"
)

// DataPlane is the invocation handler (NewDataPlane) as the auth gate sees it: a
// call to an AWS_IAM method needs a valid signature and execute-api:Invoke on
// the method, and a refusal is the API's own gateway response.
type DataPlane struct {
	*Handler
}

// IAMService is execute-api, the IAM service prefix of API invocation.
func (*DataPlane) IAMService() string { return "execute-api" }

// IAMChecks implements awsauthz.Resolver.
func (d *DataPlane) IAMChecks(r *http.Request, _ awsauthz.Scope) ([]awsauthz.Check, bool) {
	_, arn, ok := d.invokeAuthorization(r)
	if !ok {
		return nil, false
	}

	return awsauthz.Single(actionInvoke, arn), true
}

// invocationCodec writes a refused invocation as the gateway response of the
// API it calls, which the API's owner can customize.
type invocationCodec struct{ h *Handler }

// WriteError answers a call whose signature or permission is refused.
func (c invocationCodec) WriteError(w http.ResponseWriter, r *http.Request, err error) {
	code := cerrors.ReasonOf(err)
	if code == sigv4.ReasonRequestExpired || cerrors.GetCode(err) == cerrors.PermissionDenied {
		code = sigv4.ReasonAccessDenied
	}

	c.h.serveInvocation(w, r, &driver.AuthFailure{Code: code, Message: cerrors.Message(err)})
}

// WriteNotImplemented answers an invocation cloudemu does not have.
func (invocationCodec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	awsjson.REST(errorTable()).WriteNotImplemented(w, r)
}

// invokeAuthorization returns the authorizationType and ARN of the method an
// invocation routes to. ok is false when it matches none, or the driver cannot
// tell.
func (h *Handler) invokeAuthorization(r *http.Request) (authType, arn string, ok bool) {
	az, supported := h.ag.(driver.InvokeAuthorizer)
	if !supported {
		return "", "", false
	}

	t, ok := h.invokeTarget(r)
	if !ok {
		return "", "", false
	}

	return az.InvokeAuthorization(&driver.ProxyRequest{
		RestAPIID: t.apiID, StageName: t.stage, HTTPMethod: r.Method, Path: normalizePath(t.rest),
	})
}
