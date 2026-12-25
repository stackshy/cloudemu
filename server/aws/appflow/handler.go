// Package appflow implements the AWS AppFlow control-plane API (REST-JSON,
// awsRestjson1) as a server.Handler. Point the real
// aws-sdk-go-v2/service/appflow client (or the `aws appflow` CLI, or the
// aws_appflow_flow / aws_appflow_connector_profile Terraform resources) at a
// Server registered with this handler and the flow and connector-profile
// operations work end-to-end against an in-memory driver.
//
// AppFlow routes by HTTP verb + a fixed per-operation path at the root (e.g.
// POST /create-flow, POST /describe-flow, POST /tags/{resourceArn}); there is no
// X-Amz-Target header and no version prefix. Matches claims only the exact
// AppFlow operation paths and /tags paths carrying an AppFlow ARN, so it never
// shadows the S3 catch-all.
package appflow

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// Operation path roots. Every flow/connector operation is a single-segment path
// served by POST.
const (
	opCreateFlow       = "create-flow"
	opDescribeFlow     = "describe-flow"
	opUpdateFlow       = "update-flow"
	opDeleteFlow       = "delete-flow"
	opListFlows        = "list-flows"
	opStartFlow        = "start-flow"
	opStopFlow         = "stop-flow"
	opDescribeExecs    = "describe-flow-execution-records"
	opCreateProfile    = "create-connector-profile"
	opUpdateProfile    = "update-connector-profile"
	opDeleteProfile    = "delete-connector-profile"
	opDescribeProfiles = "describe-connector-profiles"
	opCancelExecs      = "cancel-flow-executions"
	opRegister         = "register-connector"
	opUpdateRegister   = "update-connector-registration"
	opUnregister       = "unregister-connector"
	opListConnectors   = "list-connectors"
	opDescConnectors   = "describe-connectors"
	opDescConnector    = "describe-connector"
	opListEntities     = "list-connector-entities"
	opDescribeEntity   = "describe-connector-entity"
	rootTags           = "tags"
)

// arnMarker scopes the shared /tags root to AppFlow ARNs.
const arnMarker = ":appflow:"

// Handler serves AWS AppFlow requests against a driver.
type Handler struct {
	af driver.AppFlow
}

// New returns an AppFlow handler backed by d.
func New(d driver.AppFlow) *Handler {
	return &Handler{af: d}
}

// operations maps each fixed single-segment AppFlow operation path to its handler.
//
//nolint:gochecknoglobals // immutable dispatch table, read-only after init.
var operations = map[string]func(*Handler, http.ResponseWriter, *http.Request){
	opCreateFlow:       (*Handler).createFlow,
	opDescribeFlow:     (*Handler).describeFlow,
	opUpdateFlow:       (*Handler).updateFlow,
	opDeleteFlow:       (*Handler).deleteFlow,
	opListFlows:        (*Handler).listFlows,
	opStartFlow:        (*Handler).startFlow,
	opStopFlow:         (*Handler).stopFlow,
	opDescribeExecs:    (*Handler).describeFlowExecutionRecords,
	opCancelExecs:      (*Handler).cancelFlowExecutions,
	opCreateProfile:    (*Handler).createConnectorProfile,
	opUpdateProfile:    (*Handler).updateConnectorProfile,
	opDeleteProfile:    (*Handler).deleteConnectorProfile,
	opDescribeProfiles: (*Handler).describeConnectorProfiles,
	opRegister:         (*Handler).registerConnector,
	opUpdateRegister:   (*Handler).updateConnectorRegistration,
	opUnregister:       (*Handler).unregisterConnector,
	opListConnectors:   (*Handler).listConnectors,
	opDescConnectors:   (*Handler).describeConnectors,
	opDescConnector:    (*Handler).describeConnector,
	opListEntities:     (*Handler).listConnectorEntities,
	opDescribeEntity:   (*Handler).describeConnectorEntity,
}

// Matches claims the exact AppFlow operation paths and /tags paths whose ARN is
// an AppFlow ARN. Operation paths are POST-only, so a GET/PUT/DELETE on an S3
// bucket that happens to share an operation's name falls through to the S3
// catch-all. The /tags root is shared with other restJson1 services, so it is
// claimed only for AppFlow ARNs; a non-AppFlow ARN falls through.
func (*Handler) Matches(r *http.Request) bool {
	return claimsRequest(r)
}

// signingName is the SigV4 signing name of the service.
const signingName = "appflow"

// Routes declares the AppFlow REST API, one POST route per operation path.
// /tags is shared with other services, so a tag call is a predicate the
// router tries in declared order.
func (*Handler) Routes() []server.Route {
	ops := slices.Sorted(maps.Keys(operations))
	routes := make([]server.Route, 0, len(ops)+1)

	for _, op := range ops {
		routes = append(routes, server.Route{
			Service: signingName, Match: server.Match{Template: "/" + op, Methods: []string{http.MethodPost}}, Owns: claimsRequest,
		})
	}

	return append(routes, server.Route{Service: signingName, Owns: claimsRequest})
}

// claimsRequest reports whether r is a request this handler serves.
func claimsRequest(r *http.Request) bool {
	segs := splitPath(escapedPath(r))
	if len(segs) == 0 {
		return false
	}

	if segs[0] == rootTags {
		return len(segs) >= 2 && strings.Contains(strings.Join(segs[1:], "/"), arnMarker)
	}

	_, ok := operations[segs[0]]

	return ok && len(segs) == 1 && r.Method == http.MethodPost
}

// ServeHTTP dispatches an AppFlow request on its operation path.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segs := splitPath(escapedPath(r))
	if len(segs) == 0 {
		notFoundPath(w, r.URL.Path)

		return
	}

	if segs[0] == rootTags {
		h.serveTags(w, r, segs[1:])

		return
	}

	h.serveOperation(w, r, segs[0])
}

// serveOperation dispatches the POST-only flow and connector operations.
func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request, op string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	serve, ok := operations[op]
	if !ok {
		notFoundPath(w, r.URL.Path)

		return
	}

	serve(h, w, r)
}

// escapedPath returns the request path preserving percent-encoding so a path
// label that contains a slash (an ARN) survives as one segment.
func escapedPath(r *http.Request) string {
	if r.URL.RawPath != "" {
		return r.URL.RawPath
	}

	return r.URL.EscapedPath()
}

// splitPath splits a URL path into its non-empty segments, percent-decoding
// each segment so an ARN label is delivered whole to a handler.
func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}

	raw := strings.Split(p, "/")
	out := make([]string, 0, len(raw))

	for _, seg := range raw {
		if dec, err := url.PathUnescape(seg); err == nil {
			out = append(out, dec)
		} else {
			out = append(out, seg)
		}
	}

	return out
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
