// Package loadbalancer implements the GCP Cloud Load Balancing REST API
// (backendServices + forwardingRules) against a CloudEmu loadbalancer driver.
// Real cloud.google.com/go/compute/apiv1 BackendServices and
// GlobalForwardingRules clients configured with a custom endpoint hit this
// handler the same way they hit compute.googleapis.com.
//
// Registration / shadowing: this handler shares the /compute/v1/projects/…
// URL space with the existing compute (server/gcp/compute) and networks
// (server/gcp/networks) handlers, but claims a disjoint set of resource types
// (backendServices / forwardingRules), whereas compute claims instances /
// operations / disks / snapshots / images and networks claims networks /
// subnetworks / firewalls. Because gcprest.ParsePath keys dispatch on the
// resource-type segment, first-match-wins routing is unambiguous and the three
// handlers can register in any order. Folding into the existing handlers was
// unnecessary since there is no route overlap. NOTE: mutating operations return
// compute#operation envelopes the SDK polls at
// /compute/v1/projects/{p}/global/operations/{name}, which the compute handler
// serves. So wire the Compute handler alongside this one when the SDK's
// Insert/Delete pollers are exercised.
//
// Driver-abstraction mapping (GCP → loadbalancer driver):
//
//	global/backendServices/{name}     → TargetGroup  (Insert/Get/List/Delete)
//	global/forwardingRules/{name}     → LoadBalancer (Insert/Get/List/Delete);
//	                                    a forwarding rule that references a
//	                                    backendService also creates a Listener
//	                                    linking the load balancer to that target
//	                                    group.
//
// Both GCP and the driver key resources by their user-assigned name (the driver
// preserves Name verbatim), so the handler resolves SDK-facing names to driver
// records via a Describe scan.
package loadbalancer

import (
	"net/http"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	providerlb "github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	resourceBackendServices = "backendServices"
	resourceForwardingRules = "forwardingRules"
)

// actionGetHealth is the POST action on a named backend service that returns the
// health of its backends (compute.backendServices.getHealth).
const actionGetHealth = "getHealth"

// reasonResourceInUse is the GCP error reason returned when a delete is rejected
// because another resource still references the target. Real GCP answers such a
// delete with HTTP 400 and this reason, so dependents are never orphaned.
const reasonResourceInUse = "resourceInUseByAnotherResource"

// Handler serves the GCP load-balancing REST surface.
type Handler struct {
	lb lbdriver.LoadBalancer
	// ops records the compute#operation names this handler mints so the compute
	// handler's shared /operations route (which serves LB operation polls)
	// resolves a real operation and 404s a bogus one. Nil in a package-level
	// server (every operation poll answered DONE, legacy behavior).
	ops *gcprest.OperationRegistry
	// buckets, when set, lets backendBuckets reject a bucketName that names no
	// existing Cloud Storage bucket.
	buckets BucketLister
	// iam keeps backend service and service attachment policies keyed by full
	// resource name.
	iam gcpiam.Store
	// net and compute, when set, let an internal forwarding rule draw its IP
	// from its subnetwork.
	net     netdriver.Networking
	compute computedriver.Compute
	// groupMu serializes instance-group namespace checks (unmanaged vs managed
	// inserts) and backend-service reference checks against group deletion.
	// Lock ordering: compute Handler.tmplMu -> groupMu -> provider store locks.
	groupMu sync.Mutex
}

// New returns a GCP load balancer handler backed by lb.
func New(lb lbdriver.LoadBalancer) *Handler {
	return &Handler{lb: lb, iam: resourceiam.New()}
}

// SetOperationRegistry wires the shared compute-operation registry so the
// operations this handler mints are resolvable (and unknown names 404) through
// the compute handler's /operations poll route.
func (h *Handler) SetOperationRegistry(reg *gcprest.OperationRegistry) { h.ops = reg }

// Matches returns true for the load-balancing resource types: backendServices,
// backendBuckets (Cloud CDN),
// forwardingRules, healthChecks, targetPools, urlMaps, the L7 front-end chain
// (targetHttpProxies, targetHttpsProxies, sslCertificates) and instanceGroups /
// regionInstanceGroups. Disjoint from the compute (instances/operations/disks/…)
// and networks (networks/subnetworks/firewalls) handlers, so registration order
// is unconstrained.
func (*Handler) Matches(r *http.Request) bool {
	rp, ok := parseLBPath(r.URL.Path)
	if !ok {
		return false
	}

	if rp.Scope == gcprest.ScopeAggregated {
		_, found := aggregatedKinds()[rp.ResourceType]
		return found
	}

	switch rp.ResourceType {
	case resourceBackendServices, resourceForwardingRules, resourceBackendBuckets, resourceServiceAttachments:
		return true
	}

	_, ok = resourceKind[rp.ResourceType]

	return ok
}

// ServeHTTP routes the request based on resource type and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := parseLBPath(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed path")
		return
	}

	r = r.WithContext(projectctx.WithProject(r.Context(), rp.Project))

	if rp.Scope == gcprest.ScopeAggregated {
		h.serveAggregated(w, r, rp)
		return
	}

	if h.serveIAM(w, r, rp) {
		return
	}

	switch rp.ResourceType {
	case resourceBackendServices:
		h.routeBackendServices(w, r, rp)
	case resourceForwardingRules:
		h.routeForwardingRules(w, r, rp)
	case resourceBackendBuckets:
		h.routeBackendBuckets(w, r, rp)
	case resourceServiceAttachments:
		h.routeServiceAttachments(w, r, rp)
	default:
		h.routeOpaqueResource(w, r, rp)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeBackendServices(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertBackendService(w, r, rp)
		case http.MethodGet:
			h.listBackendServices(w, r, rp)
		default:
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		h.backendServiceAction(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getBackendService(w, r, rp)
	case http.MethodPatch:
		h.patchBackendService(w, r, rp)
	case http.MethodPut:
		h.updateBackendService(w, r, rp)
	case http.MethodDelete:
		h.deleteBackendService(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeForwardingRules(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertForwardingRule(w, r, rp)
		case http.MethodGet:
			h.listForwardingRules(w, r, rp)
		default:
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		h.forwardingRuleAction(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getForwardingRule(w, r, rp)
	case http.MethodPatch:
		h.patchForwardingRule(w, r, rp)
	case http.MethodDelete:
		h.deleteForwardingRule(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) forwardingRuleAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch {
	case r.Method == http.MethodPost && rp.Action == actionSetLabels:
		h.setForwardingRuleLabels(w, r, rp)
	case r.Method == http.MethodPost && rp.Action == actionSetTarget:
		h.setForwardingRuleTarget(w, r, rp)
	default:
		writeUnknownVerb(w, r)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) backendServiceAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch {
	case r.Method != http.MethodPost:
		writeUnknownVerb(w, r)
	case rp.Action == actionGetHealth:
		h.getBackendServiceHealth(w, r, rp)
	case isSignedURLKeyAction(rp.Action):
		h.backendServiceSignedURLKey(w, r, rp)
	case rp.Action == actionSetSecurityPolicy || rp.Action == actionSetEdgeSecurityPolicy:
		h.setBackendServicePolicy(w, r, rp)
	default:
		writeUnknownVerb(w, r)
	}
}

// routeOpaqueResource serves the collections kept in the opaque resource store.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeOpaqueResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if _, ok := resourceKind[rp.ResourceType]; !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown resource type")
		return
	}

	if rp.ResourceType == resourceSslPolicies && rp.ResourceName == nameListAvailableFeatures && r.Method == http.MethodGet {
		gcprest.WriteJSON(w, http.StatusOK, map[string]any{"features": providerlb.SSLPolicyFeatures()})
		return
	}

	h.routeGCPResource(w, r, rp)
}

// parseLBPath parses a load-balancing request path, adding one form the generic
// gcprest.ParsePath deliberately rejects: the scopeless-global action URL the
// compute SDK uses for a few global target-proxy actions, e.g.
// /compute/v1/projects/{p}/targetHttpProxies/{name}/setUrlMap (no /global/
// segment). Only the two global target-proxy types opt into that form; every
// other path still goes through the strict parser unchanged.
func parseLBPath(path string) (gcprest.ResourcePath, bool) {
	if rp, ok := gcprest.ParsePath(path); ok {
		return rp, true
	}

	const projects = gcprest.BasePrefix + "projects/"
	if !strings.HasPrefix(path, projects) {
		return gcprest.ResourcePath{}, false
	}

	parts := strings.Split(strings.TrimPrefix(path, projects), "/")
	if len(parts) < scopelessMinParts {
		return gcprest.ResourcePath{}, false
	}

	switch parts[1] {
	case resourceTargetHTTPProxies, resourceTargetHTTPSProxies:
	default:
		return gcprest.ResourcePath{}, false
	}

	rp := gcprest.ResourcePath{
		Project:      parts[0],
		Scope:        gcprest.ScopeGlobal,
		ResourceType: parts[1],
		ResourceName: parts[2],
	}
	if len(parts) > scopelessMinParts {
		rp.Action = parts[3]
	}

	return rp, true
}

// scopelessMinParts is the segment count of a scopeless-global named-resource
// path (project / type / name).
const scopelessMinParts = 3
