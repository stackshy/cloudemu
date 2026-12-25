// Package apprunner implements the AWS App Runner control-plane API (AWS JSON
// 1.0) as a server.Handler. Point the real aws-sdk-go-v2/service/apprunner
// client (or the `aws apprunner` CLI, or the aws_apprunner_service Terraform
// resource) at a Server registered with this handler and the service, auto
// scaling configuration, connection, VPC connector, observability configuration
// and tagging operations run against an in-memory apprunner driver.
//
// App Runner uses the AWS JSON 1.0 wire shape: POST with a JSON body dispatched
// on the X-Amz-Target header, prefix "AppRunner.". This is a control-plane-only
// surface: it runs no container runtime. A service is created directly into the
// terminal RUNNING state and its pause/resume/delete transitions are applied
// synchronously.
package apprunner

import (
	"context"
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	ardriver "github.com/stackshy/cloudemu/v2/services/apprunner/driver"
)

// TargetPrefix is the X-Amz-Target prefix every App Runner operation carries. It
// is exported so the wire-server registration and the authzgate JSON-RPC service
// map can reference the single source of truth.
const TargetPrefix = "AppRunner."

// Handler serves App Runner JSON-RPC requests against an apprunner driver.
type Handler struct {
	apprunner ardriver.AppRunner
	routes    map[string]http.HandlerFunc
}

// New returns an App Runner handler backed by d.
func New(d ardriver.AppRunner) *Handler {
	h := &Handler{apprunner: d, routes: map[string]http.HandlerFunc{}}
	h.registerServiceRoutes()
	h.registerAutoScalingRoutes()
	h.registerConnectionRoutes()
	h.registerVpcConnectorRoutes()
	h.registerObservabilityRoutes()
	h.registerTagRoutes()
	registerIf(h, h.registerVpcIngressRoutes)
	registerIf(h, h.registerCustomDomainRoutes)
	registerIf(h, h.registerDefaultAutoScalingRoutes)

	return h
}

// Matches returns true for App Runner requests (X-Amz-Target of
// "AppRunner.<Operation>").
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), TargetPrefix)
}

// signingName is the SigV4 signing name of the service.
const signingName = "apprunner"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: TargetPrefix}}}
}

// ServeHTTP dispatches an App Runner operation based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), TargetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	awsjson.WriteError(w, http.StatusBadRequest, "UnknownOperationException",
		"unsupported App Runner operation: "+r.Header.Get("X-Amz-Target"))
}

// dispatch decodes a JSON request of type Req, invokes call, and writes the
// returned value as JSON (or maps the error), collapsing the decode/call/respond
// boilerplate every operation would otherwise repeat.
func dispatch[Req any](
	h *Handler, w http.ResponseWriter, r *http.Request,
	call func(*Handler, context.Context, *Req) (any, error),
) {
	var req Req
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	out, err := call(h, r.Context(), &req)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, out)
}

// writeErr maps a driver error to the closest App Runner JSON error type. Errors
// tagged with a specific exception (via driver.APIError) take precedence so
// InvalidStateException / ResourceNotFoundException surface as themselves.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var apiErr *ardriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteError(w, statusFor(apiErr.Exception), apiErr.Exception, msg)

		return
	}

	switch {
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusBadRequest, ardriver.ExResourceNotFound, msg)
	case cerrors.IsFailedPrecondition(err):
		awsjson.WriteError(w, http.StatusBadRequest, ardriver.ExInvalidState, msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, ardriver.ExInvalidRequest, msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, ardriver.ExInternalServerError, msg)
	}
}

// statusFor returns the HTTP status the real API pairs with an exception name.
// Every documented App Runner client exception is a 400 except the internal
// service error.
func statusFor(exception string) int {
	if exception == ardriver.ExInternalServerError {
		return http.StatusInternalServerError
	}

	return http.StatusBadRequest
}

// pageFromWire builds a driver pagination cursor from the common wire members.
func pageFromWire(maxResults int32, nextToken string) ardriver.Page {
	return ardriver.Page{MaxResults: maxResults, NextToken: nextToken}
}

// mapWire renders a slice of driver values as their wire shapes via conv.
func mapWire[T any, W any](items []T, conv func(T) W) []W {
	out := make([]W, 0, len(items))
	for _, it := range items {
		out = append(out, conv(it))
	}

	return out
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }

// registerIf calls register with the driver when it implements capability T.
func registerIf[T any](h *Handler, register func(T)) {
	if d, ok := h.apprunner.(T); ok {
		register(d)
	}
}

// handle adapts a typed operation (decoded request in, response out) to an HTTP
// handler: decode, call, map the error or write the JSON response.
func handle[Req, Res any](h *Handler, call func(ctx context.Context, req *Req) (Res, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dispatch(h, w, r, func(_ *Handler, ctx context.Context, req *Req) (any, error) {
			res, err := call(ctx, req)
			if err != nil {
				return nil, err
			}

			return res, nil
		})
	}
}
