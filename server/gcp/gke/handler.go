// Package gke implements the GCP Kubernetes Engine (Container) API as a
// server.Handler. Real google.golang.org/api/container/v1 clients configured
// with a custom endpoint hit this handler the same way they hit
// container.googleapis.com.
//
// Wave-1 coverage (control plane only):
//
//	POST   /v1/projects/{p}/locations/{l}/clusters
//	GET    /v1/projects/{p}/locations/{l}/clusters
//	GET    /v1/projects/{p}/locations/{l}/clusters/{c}
//	PUT    /v1/projects/{p}/locations/{l}/clusters/{c}
//	DELETE /v1/projects/{p}/locations/{l}/clusters/{c}
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:updateMaster
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setAddons
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setLocations
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setLogging
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setMonitoring
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setMasterAuth
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setLegacyAbac
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setNetworkPolicy
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setMaintenancePolicy
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:setResourceLabels
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:startIpRotation
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}:completeIpRotation
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools
//	GET    /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools
//	GET    /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools/{n}
//	PUT    /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools/{n}
//	DELETE /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools/{n}
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools/{n}:setSize
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools/{n}:setAutoscaling
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools/{n}:setManagement
//	POST   /v1/projects/{p}/locations/{l}/clusters/{c}/nodePools/{n}:rollback
//	GET    /v1/projects/{p}/locations/{l}/operations
//	GET    /v1/projects/{p}/locations/{l}/operations/{op}
//	POST   /v1/projects/{p}/locations/{l}/operations/{op}:cancel
//
// The same routes are served under /v1beta1/ (google-beta Terraform) and, for the
// legacy zonal API older gcloud and clients use, as /v1/projects/{p}/zones/{z}/
// {clusters[/{c}[/nodePools/{n}]]|operations|serverconfig} with that API's verb
// path segments (update, master, addons, locations, logging, ...).
//
// All mutating endpoints return Operation envelopes with status=DONE so SDK
// pollers terminate on the first response. Cluster.Endpoint and
// MasterAuth.ClusterCaCertificate carry stub values: see provider/gcp/gke
// for the Wave-2 deferral note.
//
// The /v1/projects/{p}/locations/{l}/ prefix is shared with Cloud Functions
// (functions/) and Cloud SQL (/v1/projects/{p}/instances). Matches narrows on
// the 4th segment so this handler claims ONLY clusters/operations URLs.
package gke

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/providers/gcp/gke"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

const (
	pathPrefix      = "/v1/projects/"
	betaPathPrefix  = "/v1beta1/projects/"
	versionV1       = "v1"
	versionV1Beta1  = "v1beta1"
	contentTypeJSON = "application/json"
	maxBodyBytes    = 1 << 20

	resourceClusters     = "clusters"
	resourceNodePools    = "nodePools"
	resourceOperations   = "operations"
	resourceServerConfig = "serverConfig"
	locationsSeg         = "locations"
	zonesSeg             = "zones"

	// Cluster sub-resources. Any other segment after clusters/{c} is not a GKE
	// path, so it fails to parse and falls through.
	subJWKS      = "jwks"
	subWellKnown = ".well-known"

	// AlloyDB-only cluster sub-collections.
	alloySubInstances = "instances"
	alloySubUsers     = "users"

	// actionResX values tag the resource an action applies to.
	actionResCluster    = "cluster"
	actionResNodePool   = "nodePool"
	actionResOperation  = "operation"
	actionResCollection = "collection"
)

// Backend is the GKE provider surface the handler calls. The provider's
// *gke.API satisfies it, so every call but the
// route probes runs the interceptor chain.
type Backend interface {
	CreateCluster(ctx context.Context, input *gke.CreateClusterInput) (*gke.Cluster, *gke.Operation, error)
	GetCluster(ctx context.Context, location, name string) (*gke.Cluster, error)
	UpdateCluster(ctx context.Context, location, name string, req *gke.UpdateClusterInput) (*gke.Operation, error)
	DeleteCluster(ctx context.Context, location, name string) (*gke.Operation, error)
	Endpoint(location, name string) string

	SetAddons(ctx context.Context, location, name string, addons map[string]json.RawMessage) (*gke.Operation, error)
	SetClusterLogging(ctx context.Context, location, name, service string) (*gke.Operation, error)
	SetClusterMonitoring(ctx context.Context, location, name, service string) (*gke.Operation, error)
	SetLegacyAbac(ctx context.Context, location, name string, enabled bool) (*gke.Operation, error)
	SetLocations(ctx context.Context, location, name string, locations []string) (*gke.Operation, error)
	SetMaintenancePolicy(ctx context.Context, location, name string, policy json.RawMessage) (*gke.Operation, error)
	SetMasterAuth(ctx context.Context, location, name, username string) (*gke.Operation, error)
	SetNetworkPolicy(ctx context.Context, location, name string, np gke.NetworkPolicy) (*gke.Operation, error)
	SetResourceLabels(ctx context.Context, location, name string, labels map[string]string, fingerprint string) (*gke.Operation, error)
	StartIPRotation(ctx context.Context, location, name string) (*gke.Operation, error)
	CompleteIPRotation(ctx context.Context, location, name string) (*gke.Operation, error)
	UpdateMaster(ctx context.Context, location, name, version string) (*gke.Operation, error)

	CreateNodePool(ctx context.Context, location, clusterName string, spec *gke.NodePoolSpec) (*gke.NodePool, *gke.Operation, error)
	GetNodePool(ctx context.Context, location, clusterName, name string) (*gke.NodePool, error)
	ListNodePools(ctx context.Context, location, clusterName string) ([]gke.NodePool, error)
	UpdateNodePool(ctx context.Context, location, clusterName, name string, input *gke.UpdateNodePoolInput) (*gke.Operation, error)
	DeleteNodePool(ctx context.Context, location, clusterName, name string) (*gke.Operation, error)
	RollbackNodePool(ctx context.Context, location, clusterName, name string) (*gke.Operation, error)
	SetNodePoolAutoscaling(
		ctx context.Context, location, clusterName, name string, on bool, minNodes, maxNodes int64,
	) (*gke.Operation, error)
	SetNodePoolManagement(
		ctx context.Context, location, clusterName, name string, autoUpgrade, autoRepair bool,
	) (*gke.Operation, error)
	SetNodePoolSize(ctx context.Context, location, clusterName, name string, count int64) (*gke.Operation, error)

	GetOperation(ctx context.Context, location, name string) (*gke.Operation, error)
	ListOperations(ctx context.Context, location string) ([]gke.Operation, error)
	CancelOperation(ctx context.Context, location, name string) error
	ListClusters(ctx context.Context, location string) ([]gke.Cluster, error)

	// Route probes: they pick the service that answers a shared path.
	HasOperation(name string) bool
	HasClusters(location string) bool
	OwnsCluster(location, name string) bool
	HasClusterNamed(name string) bool
}

// Handler serves GKE container-API REST requests against a GKE backend.
type Handler struct {
	gke Backend
	// migs (optional) keeps each node pool's backing compute MIG in sync so the
	// pool's instanceGroupUrls resolve to a targetSize == node count. Nil when no
	// compute driver is wired.
	migs InstanceGroupManagerRegistrar
	// alloy (optional) is AlloyDB's ownership view when both are mounted.
	alloy ClusterOwner
}

// New returns a GKE handler backed by m.
func New(m Backend) *Handler {
	return &Handler{gke: m}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts /v1/projects/{p}/locations/{l}/{clusters|operations|
// serverConfig}/... paths. Anything else (functions, instances, databases)
// belongs to a different handler and falls through.
//
// For a named operation poll it claims ONLY operations this GKE mock recorded,
// so the shared LRO handler still answers foreign location operations
// (artifactregistry, eventarc, memorystore, …). This lets the handler register
// ahead of the LRO poller and return GKE's richer operation shape for its own
// ops without shadowing everyone else's.
func (h *Handler) claims(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, pathPrefix) && !strings.HasPrefix(r.URL.Path, betaPathPrefix) {
		return false
	}

	p, ok := parsePath(r.URL.Path)
	if !ok || sharedpath.Yield(r, sharedpath.Container, sharedpath.AlloyDB, sharedpath.ManagedKafka) {
		return false
	}

	switch p.resource {
	case resourceClusters:
		return h.matchesSharedCluster(r, &p)
	case resourceServerConfig:
		return true
	case resourceOperations:
		// A named operation (a GET poll or a :cancel) is claimed only when
		// this GKE mock actually recorded it, so a foreign-service operation
		// (artifactregistry, eventarc, memorystore, …) falls through to the
		// shared LRO handler instead of being falsely 404'd or canceled here.
		if p.name != "" {
			return h.gke.HasOperation(p.name)
		}

		// Unnamed collection GET (operations.list) stays with GKE on /v1. Every
		// /v1beta1 service serves the same locations/{l}/operations path, so GKE
		// claims it there only when the request is addressed to container.
		if p.version == versionV1Beta1 {
			return sharedpath.Is(r, sharedpath.Container)
		}

		return true
	default:
		return false
	}
}

// isZonalPath reports whether r has the zonal form of a path GKE serves. No other
// service shares that form.
func isZonalPath(r *http.Request) bool {
	p, ok := parsePath(r.URL.Path)

	return ok && p.legacy
}

// Routes declares the server config and the zonal paths and, shared, the
// clusters and operations.
func (h *Handler) Routes() []server.Route {
	return append(sharedpath.Routes(sharedpath.Container, h.claims,
		pathPrefix+"{project}/locations/{location}/"+resourceServerConfig,
		betaPathPrefix+"{project}/locations/{location}/"+resourceServerConfig,
	),
		sharedpath.Shared(resourceClusters).Choose(sharedpath.Container, h.claims),
		sharedpath.CollectionVerbs().Choose(sharedpath.Container, h.claims),
		sharedpath.LocationOperations().Choose(sharedpath.Container, h.claims),
		server.Route{Service: sharedpath.Container, Match: server.Match{Template: pathPrefix + "{project}/" + zonesSeg + "/**"}, Owns: isZonalPath},
		server.Route{Service: sharedpath.Container, Match: server.Match{Template: betaPathPrefix + "{project}/" + zonesSeg + "/**"}, Owns: isZonalPath},
	)
}

// gkePath holds the parsed components of a GKE URL.
type gkePath struct {
	version   string // "v1" or "v1beta1"
	legacy    bool   // true for the zonal /v1/projects/{p}/zones/{z}/... form
	project   string
	location  string
	resource  string // "clusters" or "operations"
	name      string // cluster name or operation name
	subRes    string // "nodePools" when present
	subName   string // node-pool name
	action    string // ":setLogging", ":setSize", ":cancel", etc. (no leading colon)
	actionRes string // resource the action applies to: "cluster" or "nodePool" or "operation"
}

// parsePath splits a GKE URL into a gkePath. Returns ok=false on malformed.
// Both the location form (/v1/projects/{p}/locations/{l}/...) and the legacy
// zonal form (/v1/projects/{p}/zones/{z}/...) parse, as do their /v1beta1/
// twins; the legacy form is normalized onto the same fields (the zone becomes
// the location, its verb suffixes become the :action names).
func parsePath(urlPath string) (gkePath, bool) {
	version, rest := versionVariant(urlPath)
	if version == "" {
		return gkePath{}, false
	}

	parts := strings.Split(rest, "/")

	const (
		minParts    = 4 // {project}/locations/{location}/{resource}
		idxProject  = 0
		idxScope    = 1
		idxLocation = 2
		idxResource = 3
		idxName     = 4
		idxSubRes   = 5
		idxSubName  = 6
	)

	if len(parts) < minParts {
		return gkePath{}, false
	}

	if parts[idxScope] == zonesSeg {
		return parseLegacyPath(version, parts)
	}

	if parts[idxScope] != locationsSeg {
		return gkePath{}, false
	}

	out := gkePath{
		version:  version,
		project:  parts[idxProject],
		location: parts[idxLocation],
		resource: parts[idxResource],
	}

	// 4th segment may be "{resource}:{action}" for collection-level actions
	// (none today, but keep symmetry with cloudfunctions).
	if base, action, ok := splitColon(out.resource); ok {
		out.resource = base
		out.action = action
		out.actionRes = actionResCollection
	}

	if len(parts) > idxName {
		parseNameSegment(&out, parts[idxName])
	}

	if len(parts) > idxSubRes {
		out.subRes = parts[idxSubRes]
		if !knownClusterSub(out.resource, out.subRes) {
			return gkePath{}, false
		}
	}

	if len(parts) > idxSubName {
		parseSubNameSegment(&out, parts[idxSubName])
	}

	return out, true
}

// versionVariant strips the API version prefix and returns the version with the
// remaining {project}/... path; version is empty when the path is neither form.
func versionVariant(urlPath string) (version, rest string) {
	switch {
	case strings.HasPrefix(urlPath, pathPrefix):
		return versionV1, strings.TrimPrefix(urlPath, pathPrefix)
	case strings.HasPrefix(urlPath, betaPathPrefix):
		return versionV1Beta1, strings.TrimPrefix(urlPath, betaPathPrefix)
	default:
		return "", ""
	}
}

// Cluster and node pool action names (the :verb suffix of a location-form URL).
const (
	actUpdate               = "update"
	actUpdateMaster         = "updateMaster"
	actSetAddons            = "setAddons"
	actSetLocations         = "setLocations"
	actSetLogging           = "setLogging"
	actSetMonitoring        = "setMonitoring"
	actSetMasterAuth        = "setMasterAuth"
	actSetLegacyAbac        = "setLegacyAbac"
	actSetNetworkPolicy     = "setNetworkPolicy"
	actSetMaintenancePolicy = "setMaintenancePolicy"
	actSetResourceLabels    = "setResourceLabels"
	actStartIPRotation      = "startIpRotation"
	actCompleteIPRotation   = "completeIpRotation"
	actSetSize              = "setSize"
	actSetAutoscaling       = "setAutoscaling"
	actSetManagement        = "setManagement"
	actRollback             = "rollback"
)

// legacyClusterActions maps the zonal API's cluster verb segments to action names.
var legacyClusterActions = map[string]string{ //nolint:gochecknoglobals // read-only table.
	actUpdate: actUpdate, "logging": actSetLogging, "monitoring": actSetMonitoring, "addons": actSetAddons,
	"locations": actSetLocations, "master": actUpdateMaster, "legacyAbac": actSetLegacyAbac,
	"resourceLabels": actSetResourceLabels, actSetNetworkPolicy: actSetNetworkPolicy,
	actSetMaintenancePolicy: actSetMaintenancePolicy, actSetMasterAuth: actSetMasterAuth,
	actStartIPRotation: actStartIPRotation, actCompleteIPRotation: actCompleteIPRotation,
}

// legacyNodePoolActions maps the zonal API's node pool verb segments.
var legacyNodePoolActions = map[string]string{ //nolint:gochecknoglobals // read-only table.
	actUpdate: actUpdate, "autoscaling": actSetAutoscaling, actSetManagement: actSetManagement,
	actSetSize: actSetSize, actRollback: actRollback,
}

// parseLegacyPath parses /{project}/zones/{zone}/{clusters|operations|serverconfig}/...
func parseLegacyPath(version string, parts []string) (gkePath, bool) {
	const (
		idxResource = 3
		idxName     = 4
		idxSub      = 5
		idxSubName  = 6
		idxSubVerb  = 7
	)

	out := gkePath{
		version:  version,
		legacy:   true,
		project:  parts[0],
		location: parts[2],
		resource: parts[idxResource],
	}

	switch out.resource {
	case "serverconfig", resourceServerConfig:
		out.resource = resourceServerConfig
		return out, len(parts) == idxName
	case resourceClusters, resourceOperations:
	default:
		return gkePath{}, false
	}

	if len(parts) > idxName {
		parseNameSegment(&out, parts[idxName])
	}

	if len(parts) <= idxSub {
		return out, true
	}

	if out.resource != resourceClusters {
		return gkePath{}, false
	}

	return parseLegacySub(&out, parts[idxSub:], idxSubName-idxSub, idxSubVerb-idxSub)
}

// parseLegacySub parses what follows clusters/{c} in the zonal form: a verb
// segment, or nodePools[/{n}[/{verb}]].
func parseLegacySub(out *gkePath, rest []string, idxName, idxVerb int) (gkePath, bool) {
	if rest[0] != resourceNodePools {
		action, ok := legacyClusterActions[rest[0]]
		if !ok || len(rest) > 1 {
			return gkePath{}, false
		}

		out.action, out.actionRes = action, actionResCluster

		return *out, true
	}

	out.subRes = resourceNodePools

	if len(rest) > idxName {
		parseSubNameSegment(out, rest[idxName])
	}

	if len(rest) > idxVerb {
		action, ok := legacyNodePoolActions[rest[idxVerb]]
		if !ok || len(rest) > idxVerb+1 {
			return gkePath{}, false
		}

		out.action, out.actionRes = action, actionResNodePool
	}

	return *out, true
}

// knownClusterSub reports whether sub is a GKE sub-resource of a cluster. The
// AlloyDB sub-collections are accepted so the shared rules can yield them.
func knownClusterSub(resource, sub string) bool {
	if resource != resourceClusters {
		return true
	}

	switch sub {
	case resourceNodePools, subJWKS, subWellKnown, alloySubInstances, alloySubUsers:
		return true
	default:
		return false
	}
}

func parseNameSegment(out *gkePath, seg string) {
	base, action, ok := splitColon(seg)
	if !ok {
		out.name = seg
		return
	}

	out.name = base
	out.action = action

	if out.resource == resourceOperations {
		out.actionRes = actionResOperation
	} else {
		out.actionRes = actionResCluster
	}
}

func parseSubNameSegment(out *gkePath, seg string) {
	base, action, ok := splitColon(seg)
	if !ok {
		out.subName = seg
		return
	}

	out.subName = base
	out.action = action
	out.actionRes = actionResNodePool
}

func splitColon(s string) (base, action string, ok bool) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return s, "", false
	}

	return s[:i], s[i+1:], true
}

// ServeHTTP routes based on the parsed path.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, ok := parsePath(r.URL.Path)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "malformed path")
		return
	}

	switch p.resource {
	case resourceClusters:
		h.serveClusters(w, r, &p)
	case resourceOperations:
		h.serveOperations(w, r, &p)
	case resourceServerConfig:
		h.serveServerConfig(w, r)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported resource: "+p.resource)
	}
}

// serveServerConfig answers GET /v1/projects/{p}/locations/{l}/serverConfig
// with the default/valid cluster and node versions, so `gcloud container
// get-server-config` and SDK version validation succeed.
func (*Handler) serveServerConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	writeJSON(w, http.StatusOK, defaultServerConfig())
}

func (h *Handler) serveClusters(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if p.action != "" && p.actionRes == actionResCluster {
		h.clusterAction(w, r, p)
		return
	}

	switch p.subRes {
	case resourceNodePools:
		h.serveNodePools(w, r, p)
		return
	case subJWKS, subWellKnown:
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", p.subRes+" is not implemented")
		return
	case alloySubInstances, alloySubUsers:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported resource: "+p.subRes)
		return
	}

	if p.name == "" {
		h.serveClusterCollection(w, r, p)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getCluster(w, r, p)
	case http.MethodPut:
		h.updateCluster(w, r, p)
	case http.MethodDelete:
		h.deleteCluster(w, r, p)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveClusterCollection(w http.ResponseWriter, r *http.Request, p *gkePath) {
	switch r.Method {
	case http.MethodPost:
		if !h.sharedCreateConflict(w, r, p, "") {
			h.createCluster(w, r, p)
		}
	case http.MethodGet:
		h.listClusters(w, r, p)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveNodePools(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if p.action != "" && p.actionRes == actionResNodePool {
		h.nodePoolAction(w, r, p)
		return
	}

	if p.subName == "" {
		switch r.Method {
		case http.MethodPost:
			h.createNodePool(w, r, p)
		case http.MethodGet:
			h.listNodePools(w, r, p)
		default:
			writeMethodNotAllowed(w)
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getNodePool(w, r, p)
	case http.MethodPut:
		h.updateNodePool(w, r, p)
	case http.MethodDelete:
		h.deleteNodePool(w, r, p)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveOperations(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if p.action == "cancel" && p.actionRes == actionResOperation {
		h.cancelOperation(w, r, p)
		return
	}

	if p.name == "" {
		h.listOperations(w, r, p)
		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	op, err := h.gke.GetOperation(r.Context(), p.location, p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toOperationResource(op, p.ref()))
}

func (h *Handler) cancelOperation(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	if err := h.gke.CancelOperation(r.Context(), p.location, p.name); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) listOperations(w http.ResponseWriter, r *http.Request, p *gkePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	ops, err := h.gke.ListOperations(r.Context(), p.location)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listOperationsResp{Operations: make([]gkeOperation, 0, len(ops))}
	for i := range ops {
		out.Operations = append(out.Operations, toOperationResource(&ops[i], p.ref()))
	}

	writeJSON(w, http.StatusOK, out)
}

// writeMethodNotAllowed answers 405 with google.rpc.Code UNIMPLEMENTED, the code
// Google's gRPC-gateway maps an unsupported HTTP method to.
func writeMethodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "UNIMPLEMENTED", "Method not allowed.")
}

// ref returns the project and API version a response's links are built from.
func (p *gkePath) ref() apiRef { return apiRef{project: p.project, version: p.version} }
