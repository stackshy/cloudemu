// Package glue implements the AWS Glue JSON 1.1 protocol as a server.Handler.
// Point the real aws-sdk-go-v2/service/glue client (or the `aws glue` CLI) at a
// Server registered with this handler and Data Catalog, crawler, job, trigger,
// workflow, blueprint, schema-registry, dev-endpoint, and tag operations run
// against an in-memory Glue driver.
//
// Glue uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on the
// X-Amz-Target header, prefix "AWSGlue.").
package glue

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	gluedriver "github.com/stackshy/cloudemu/v2/services/glue/driver"
)

const targetPrefix = "AWSGlue."

// Handler serves Glue JSON-RPC requests against a Glue driver.
type Handler struct {
	glue   gluedriver.Glue
	routes map[string]http.HandlerFunc
}

// New returns a Glue handler backed by d.
func New(d gluedriver.Glue) *Handler {
	h := &Handler{glue: d}
	h.routes = map[string]http.HandlerFunc{}
	h.registerCatalogRoutes()
	h.registerComputeRoutes()
	h.registerRegistryRoutes()
	h.registerSynthesizedRoutes()

	return h
}

// Matches returns true for Glue-shaped requests (X-Amz-Target of
// "AWSGlue.<Operation>").
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// signingName is the SigV4 signing name of the service.
const signingName = "glue"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches Glue operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	awsjson.WriteError(w, http.StatusBadRequest, "UnknownOperationException",
		"unsupported Glue operation: "+r.Header.Get("X-Amz-Target"))
}

// dispatch decodes a JSON request of type Req, invokes call, and writes the
// returned value as JSON (or maps the error). It collapses the identical
// decode/call/respond boilerplate every operation would otherwise repeat.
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

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
