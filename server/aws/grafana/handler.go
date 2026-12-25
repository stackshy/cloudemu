// Package grafana implements the Amazon Managed Grafana control-plane API
// (restJson1) as a server.Handler. Point the real aws-sdk-go-v2/service/grafana
// client (or the `aws grafana` CLI, or the aws_grafana_* Terraform resources) at
// a Server registered with this handler and every operation works end-to-end
// against an in-memory driver.
//
// Grafana routes by HTTP verb + path at the root (e.g. POST /workspaces,
// GET /workspaces/{id}, PUT /workspaces/{id}/configuration, POST /tags/{arn});
// there is no X-Amz-Target header and no version prefix. Matches claims the
// /workspaces tree, GET /versions when it is signed for Grafana, and the /tags
// paths carrying a Grafana ARN (scoped by the ":grafana:" marker), so it runs
// before the S3 catch-all and never shadows a sibling service.
package grafana

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// SigV4 credential-scope services. The Amazon Managed Prometheus (amp) SDK signs
// as aps. Grafana and APS both root workspace CRUD at /workspaces, so Grafana
// yields that tree when the request is signed for APS.
const (
	sigV4ServiceAPS     = "aps"
	sigV4ServiceGrafana = "grafana"
)

// Path roots at the service root.
const (
	rootWorkspaces = "workspaces"
	rootVersions   = "versions"
	rootTags       = "tags"
)

// Positions of the ids in a split /workspaces/{id}/{sub}/{child}/{sub}/{leaf}
// path.
const (
	segWorkspace = 1
	segChild     = 3
	segLeaf      = 5
)

// arnMarker scopes the shared /tags root to Grafana ARNs.
const arnMarker = ":grafana:"

// Handler serves Amazon Managed Grafana requests against a driver.
type Handler struct {
	g      driver.Grafana
	routes map[string]map[string]operation // path shape, then method
}

// operation is one API operation: its name, as CloudTrail records it, and the
// function that serves it given the decoded path segments.
type operation struct {
	name  string
	serve func(w http.ResponseWriter, r *http.Request, segs []string)
}

// New returns a Grafana handler backed by d.
func New(d driver.Grafana) *Handler {
	h := &Handler{g: d}
	h.routes = h.buildRoutes()

	return h
}

// buildRoutes maps each path shape, with ids replaced by "*", to its operations.
func (h *Handler) buildRoutes() map[string]map[string]operation {
	return map[string]map[string]operation{
		rootWorkspaces: {
			http.MethodGet:  {"ListWorkspaces", h.listWorkspaces},
			http.MethodPost: {"CreateWorkspace", h.createWorkspace},
		},
		"workspaces/*": {
			http.MethodGet:    {"DescribeWorkspace", h.describeWorkspace},
			http.MethodPut:    {"UpdateWorkspace", h.updateWorkspace},
			http.MethodDelete: {"DeleteWorkspace", h.deleteWorkspace},
		},
		"workspaces/*/configuration": {
			http.MethodGet: {"DescribeWorkspaceConfiguration", h.describeWorkspaceConfiguration},
			http.MethodPut: {"UpdateWorkspaceConfiguration", h.updateWorkspaceConfiguration},
		},
		"workspaces/*/authentication": {
			http.MethodGet:  {"DescribeWorkspaceAuthentication", h.describeWorkspaceAuthentication},
			http.MethodPost: {"UpdateWorkspaceAuthentication", h.updateWorkspaceAuthentication},
		},
		"workspaces/*/licenses/*": {
			http.MethodPost:   {"AssociateLicense", h.associateLicense},
			http.MethodDelete: {"DisassociateLicense", h.disassociateLicense},
		},
		"workspaces/*/permissions": {
			http.MethodGet:   {"ListPermissions", h.listPermissions},
			http.MethodPatch: {"UpdatePermissions", h.updatePermissions},
		},
		"workspaces/*/apikeys":   {http.MethodPost: {"CreateWorkspaceApiKey", h.createAPIKey}},
		"workspaces/*/apikeys/*": {http.MethodDelete: {"DeleteWorkspaceApiKey", h.deleteAPIKey}},
		"workspaces/*/serviceaccounts": {
			http.MethodGet:  {"ListWorkspaceServiceAccounts", h.listServiceAccounts},
			http.MethodPost: {"CreateWorkspaceServiceAccount", h.createServiceAccount},
		},
		"workspaces/*/serviceaccounts/*": {
			http.MethodDelete: {"DeleteWorkspaceServiceAccount", h.deleteServiceAccount},
		},
		"workspaces/*/serviceaccounts/*/tokens": {
			http.MethodGet:  {"ListWorkspaceServiceAccountTokens", h.listServiceAccountTokens},
			http.MethodPost: {"CreateWorkspaceServiceAccountToken", h.createServiceAccountToken},
		},
		"workspaces/*/serviceaccounts/*/tokens/*": {
			http.MethodDelete: {"DeleteWorkspaceServiceAccountToken", h.deleteServiceAccountToken},
		},
		rootVersions: {http.MethodGet: {"ListVersions", h.listVersions}},
		"tags/*": {
			http.MethodGet:    {"ListTagsForResource", h.listTagsForResource},
			http.MethodPost:   {"TagResource", h.tagResource},
			http.MethodDelete: {"UntagResource", h.untagResource},
		},
	}
}

// pathShape returns the key of a path in the route table. Ids sit at the odd
// positions; an ARN under /tags may span several segments.
func pathShape(segs []string) string {
	if len(segs) > 1 && segs[0] == rootTags {
		return rootTags + "/*"
	}

	shape := make([]string, len(segs))

	for i, seg := range segs {
		if i%2 == 1 {
			seg = "*"
		}

		shape[i] = seg
	}

	return strings.Join(shape, "/")
}

// Matches claims the Grafana path shapes. The /tags root is shared with other
// restJson1 services, so it is claimed only for Grafana ARNs; a non-Grafana ARN
// falls through. An unknown sub-resource falls through to the S3 catch-all.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claimsRequest(r)
}

// Routes declares the Managed Grafana REST API. /workspaces is shared with
// APS and /tags with other services, so those calls are a predicate the
// router tries in declared order.
func (h *Handler) Routes() []server.Route {
	return []server.Route{
		{
			Service: sigV4ServiceGrafana,
			Match:   server.Match{Template: "/" + rootVersions, Methods: []string{http.MethodGet}},
			Owns:    h.claimsRequest,
		},
		{Service: sigV4ServiceGrafana, Owns: h.claimsRequest},
	}
}

// claimsRequest reports whether r is a request this handler serves.
func (h *Handler) claimsRequest(r *http.Request) bool {
	segs := splitPath(escapedPath(r))
	if len(segs) == 0 {
		return false
	}

	methods, known := h.routes[pathShape(segs)]
	if !known {
		return false
	}

	switch segs[0] {
	case rootWorkspaces:
		// The /workspaces tree is shared with APS. When the request is SigV4-signed
		// for the amp (aps) service it belongs to APS, so Grafana yields; an
		// unsigned or grafana-signed request stays with Grafana (registered first).
		if sigv4.Service(r) == sigV4ServiceAPS {
			return false
		}

		_, ok := methods[r.Method]

		return ok || len(segs) > 1
	case rootVersions:
		// GET /versions also lists an S3 bucket named "versions", so only a request
		// signed for Grafana is claimed.
		return r.Method == http.MethodGet && sigv4.Service(r) == sigV4ServiceGrafana
	default:
		return strings.Contains(strings.Join(segs[1:], "/"), arnMarker)
	}
}

// ServeHTTP dispatches a Grafana request on its path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segs := splitPath(escapedPath(r))

	methods, ok := h.routes[pathShape(segs)]
	if !ok {
		notFoundPath(w, r.URL.Path)

		return
	}

	op, ok := methods[r.Method]
	if !ok {
		methodNotAllowed(w)

		return
	}

	op.serve(w, r, segs)
}

// OperationName returns the API operation of a request for CloudTrail, or ""
// when the method and path match no operation.
func (h *Handler) OperationName(r *http.Request) string {
	return h.routes[pathShape(splitPath(escapedPath(r)))][r.Method].name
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
// each segment so an ARN or id label is delivered whole to a handler.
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
func (*Handler) IAMService() string { return sigV4ServiceGrafana }
