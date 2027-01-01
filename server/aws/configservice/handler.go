// Package configservice implements the AWS Config (configservice) JSON 1.1
// protocol as a server.Handler. Point the real
// aws-sdk-go-v2/service/configservice client (or the `aws configservice` CLI) at
// a Server registered with this handler and Config operations run against an
// in-memory Config driver.
//
// Config uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on the
// X-Amz-Target header, prefix "StarlingDoveService.").
package configservice

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	cfgdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

const targetPrefix = "StarlingDoveService."

// invalidRequest builds a ValidationException-tagged error for malformed
// operation inputs the wire layer rejects before reaching the driver.
func invalidRequest(msg string) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, cfgdriver.ExValidation, "%s", msg)
}

// Driver type aliases for terse use in op handlers.
type (
	cfgResourceKey          = cfgdriver.ResourceKey
	cfgRemediationConfig    = cfgdriver.RemediationConfiguration
	cfgRemediationException = cfgdriver.RemediationException
)

// Handler serves AWS Config JSON-RPC requests against a Config driver. AccountID
// and Region are used only to stamp synthesized aggregate-query results with a
// plausible source account/region.
type Handler struct {
	cfg       cfgdriver.Config
	accountID string
	region    string
	routes    map[string]http.HandlerFunc
}

// New returns a Config handler backed by d, stamping synthesized aggregate
// results with accountID/region.
func New(d cfgdriver.Config, accountID, region string) *Handler {
	h := &Handler{cfg: d, accountID: accountID, region: region}
	h.routes = h.buildRoutes()

	return h
}

// signingName is the SigV4 signing name of the service.
const signingName = "config"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(awsjson.RPC(errorTable()), []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}})
}

// ServeHTTP dispatches Config operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	writeErr(w, cerrors.New(cerrors.Unimplemented, "unsupported Config operation: "+r.Header.Get("X-Amz-Target")))
}

// The continuation token's key in the two casings Config uses.
const (
	keyNextToken      = "NextToken"
	keyNextTokenLower = "nextToken"
	keyFailedItems    = "FailedItems"
)

// dispatch decodes a JSON request of type Req, invokes call, and writes the
// returned value as JSON (or maps the error).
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

	// Config leaves the continuation token out on the last page. Response structs
	// use omitempty; the map responses are trimmed here.
	if m, ok := out.(map[string]any); ok {
		for _, k := range []string{keyNextToken, keyNextTokenLower} {
			if m[k] == "" {
				delete(m, k)
			}
		}
	}

	wire.WriteJSON(w, out)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
