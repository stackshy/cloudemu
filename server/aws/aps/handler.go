// Package aps implements the Amazon Managed Service for Prometheus (APS)
// control-plane API (REST-JSON, awsRestjson1) as a server.Handler. Point the
// real aws-sdk-go-v2/service/amp client (or the `aws amp` CLI, or the
// aws_prometheus_workspace / aws_prometheus_rule_group_namespace /
// aws_prometheus_alert_manager_definition / aws_prometheus_scraper Terraform
// resources) at a Server registered with this handler and every APS
// control-plane operation works end-to-end against an in-memory driver.
//
// APS routes by HTTP verb + path (e.g. POST /workspaces, GET
// /workspaces/{workspaceId}, PUT /workspaces/{workspaceId}/rulegroupsnamespaces/
// {name}); there is no X-Amz-Target header and no version prefix. The route claims
// the /workspaces tree, the /scrapers and /scraperconfiguration trees when signed
// for APS, and the /tags paths that carry an APS (:aps:) ARN or are signed for
// APS, so it runs before the S3 catch-all and never shadows a sibling service's
// tag operations.
package aps

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// sigV4ServiceGrafana is the SigV4 credential-scope service the Amazon Managed
// Grafana SDK signs under. APS and Grafana both root workspace CRUD at
// /workspaces, so APS yields that tree when the request is signed for Grafana.
const sigV4ServiceGrafana = "grafana"

// Path roots at the service root.
const (
	rootWorkspaces           = "workspaces"
	rootScrapers             = "scrapers"
	rootScraperConfiguration = "scraperconfiguration"
	rootTags                 = "tags"
)

// Sub-resource segments under a workspace.
const (
	subAlias                = "alias"
	subLogging              = "logging"
	subRuleGroupsNamespaces = "rulegroupsnamespaces"
	subAlertManager         = "alertmanager"
	subDefinition           = "definition"
	subQuery                = "query"
	subConfiguration        = "configuration"
	subPolicy               = "policy"
	subAnomalyDetectors     = "anomalydetectors"
)

// subLoggingConfiguration is the one sub-resource of a scraper.
const subLoggingConfiguration = "logging-configuration"

// Path depths below a root.
const (
	depthCollection = iota
	depthItem
	depthSub
	depthSubLeaf
)

// arnMarker scopes the shared /tags root to APS ARNs.
const arnMarker = ":aps:"

// Handler serves Amazon APS requests against a driver.
type Handler struct {
	aps driver.APS
}

// New returns an APS handler backed by d.
func New(d driver.APS) *Handler {
	return &Handler{aps: d}
}

// signingName is the SigV4 signing name of the service.
const signingName = "aps"

// Routes declares the Amazon Managed Prometheus REST API. /workspaces is
// shared with Grafana and /tags with other services, so every call is a
// predicate the router tries in declared order.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(awsjson.REST(awsjson.RESTErrors()), []server.Route{
		{Service: signingName, Owns: claimsRequest},
	})
}

// claimsRequest reports whether r is a request this handler serves.
func claimsRequest(r *http.Request) bool {
	segs := splitPath(escapedPath(r))
	if len(segs) == 0 {
		return false
	}

	switch segs[0] {
	case rootWorkspaces:
		// The /workspaces tree is shared with Grafana. A request SigV4-signed for
		// the grafana service belongs to Grafana, so APS yields; an unsigned or
		// aps-signed request is claimed here.
		if sigv4.Service(r) == sigV4ServiceGrafana {
			return false
		}

		return matchesWorkspace(segs[1:])
	case rootScrapers, rootScraperConfiguration:
		return matchesScraper(sigv4.Service(r), segs)
	case rootTags:
		return len(segs) >= 2 && matchesTags(sigv4.Service(r), strings.Join(segs[1:], "/"))
	default:
		return false
	}
}

// matchesScraper reports whether segs is a scraper operation. The roots are also
// valid bucket names, so a request that is not signed for APS, as every AWS SDK
// signs it, is left to S3.
func matchesScraper(service string, segs []string) bool {
	if service != signingName {
		return false
	}

	switch below := segs[1:]; len(below) {
	case depthCollection:
		return true
	case depthItem:
		return segs[0] == rootScrapers
	case depthSub:
		return segs[0] == rootScrapers && below[1] == subLoggingConfiguration
	default:
		return false
	}
}

// matchesTags claims the tag operations on an APS ARN, and any that are signed
// for APS, so a malformed ARN is answered by APS itself.
func matchesTags(service, resourceArn string) bool {
	return service == signingName || strings.Contains(resourceArn, arnMarker)
}

// matchesWorkspace reports whether rest (the segments below /workspaces) is a
// known APS operation shape. A deeper or unknown shape falls through to the S3
// catch-all.
func matchesWorkspace(rest []string) bool {
	switch len(rest) {
	case depthCollection, depthItem:
		return true
	case depthSub:
		switch rest[1] {
		case subAlias, subLogging, subRuleGroupsNamespaces, subConfiguration, subPolicy, subAnomalyDetectors:
			return true
		default:
			return false
		}
	case depthSubLeaf:
		switch rest[1] {
		case subRuleGroupsNamespaces, subAnomalyDetectors:
			return true
		case subAlertManager:
			return rest[2] == subDefinition
		case subLogging:
			return rest[2] == subQuery
		default:
			return false
		}
	default:
		return false
	}
}

// ServeHTTP dispatches an APS request on its path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segs := splitPath(escapedPath(r))
	if len(segs) == 0 {
		notFoundPath(w, r.URL.Path)

		return
	}

	// The DELETE operations carry their client token in the query.
	if q := r.URL.Query(); r.Method == http.MethodDelete && q.Has(queryClientToken) {
		r = r.WithContext(driver.WithClientToken(r.Context(), q.Get(queryClientToken)))
	}

	switch segs[0] {
	case rootWorkspaces:
		h.serveWorkspaces(w, r, segs[1:])
	case rootScrapers:
		h.serveScrapers(w, r, segs[1:])
	case rootScraperConfiguration:
		h.serveDefaultScraperConfiguration(w, r)
	case rootTags:
		h.serveTags(w, r, segs[1:])
	default:
		notFoundPath(w, r.URL.Path)
	}
}

// serveWorkspaces routes the /workspaces tree.
func (h *Handler) serveWorkspaces(w http.ResponseWriter, r *http.Request, rest []string) {
	switch len(rest) {
	case depthCollection:
		h.serveWorkspaceCollection(w, r)
	case depthItem:
		h.serveWorkspaceItem(w, r, rest[0])
	case depthSub:
		h.serveWorkspaceSub(w, r, rest[0], rest[1])
	case depthSubLeaf:
		h.serveWorkspaceSubLeaf(w, r, rest[0], rest[1], rest[2])
	default:
		notFoundPath(w, r.URL.Path)
	}
}

// serveWorkspaceCollection routes GET /workspaces (list) and POST /workspaces
// (create).
func (h *Handler) serveWorkspaceCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listWorkspaces(w, r)
	case http.MethodPost:
		h.createWorkspace(w, r)
	default:
		methodNotAllowed(w)
	}
}

// serveWorkspaceItem routes the verb-keyed operations on /workspaces/{id}.
func (h *Handler) serveWorkspaceItem(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.describeWorkspace(w, r, id)
	case http.MethodDelete:
		h.deleteWorkspace(w, r, id)
	default:
		methodNotAllowed(w)
	}
}

// serveWorkspaceSub routes /workspaces/{id}/{sub}.
func (h *Handler) serveWorkspaceSub(w http.ResponseWriter, r *http.Request, id, sub string) {
	switch sub {
	case subAlias:
		h.serveAlias(w, r, id)
	case subLogging:
		h.serveLogging(w, r, id)
	case subRuleGroupsNamespaces:
		h.serveRuleGroupsCollection(w, r, id)
	case subConfiguration:
		h.serveConfiguration(w, r, id)
	case subPolicy:
		h.servePolicy(w, r, id)
	case subAnomalyDetectors:
		h.serveAnomalyDetectorCollection(w, r, id)
	default:
		notFoundPath(w, r.URL.Path)
	}
}

// serveWorkspaceSubLeaf routes /workspaces/{id}/{sub}/{leaf}.
func (h *Handler) serveWorkspaceSubLeaf(w http.ResponseWriter, r *http.Request, id, sub, leaf string) {
	switch {
	case sub == subRuleGroupsNamespaces:
		h.serveRuleGroupsItem(w, r, id, leaf)
	case sub == subAlertManager && leaf == subDefinition:
		h.serveAlertManager(w, r, id)
	case sub == subLogging && leaf == subQuery:
		h.serveQueryLogging(w, r, id)
	case sub == subAnomalyDetectors:
		h.serveAnomalyDetectorItem(w, r, id, leaf)
	default:
		notFoundPath(w, r.URL.Path)
	}
}

// escapedPath returns the request path preserving percent-encoding so a path
// label that contains a slash (an ARN) survives as one segment.
func escapedPath(r *http.Request) string {
	if r.URL.RawPath != "" {
		return r.URL.RawPath
	}

	return r.URL.EscapedPath()
}

// splitPath splits a URL path into its non-empty segments, percent-decoding each
// segment so an ARN or name label is delivered whole to a handler.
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
