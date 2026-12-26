// Package vertexai implements the Google Cloud Vertex AI
// (aiplatform.googleapis.com) REST API as a server.Handler. Real
// google.golang.org/api/aiplatform/v1 clients (and any REST caller) configured
// with a custom endpoint hit this handler the same way they hit
// {location}-aiplatform.googleapis.com.
//
// Control-plane mutations return google.longrunning.Operation envelopes with
// done=true AND the typed result populated in response (with its @type), so SDK
// pollers terminate on the first poll and unmarshal the resource straight off
// the operation. Job-family creates return the resource directly (synchronous).
// predict / generateContent are synchronous data-plane calls.
//
// The /v1/projects/{p}/locations/{l}/ prefix is shared with Cloud Functions,
// Cloud SQL and GKE; Matches narrows on the Vertex collection segment so this
// handler claims only its own URLs. It also claims /v1/publishers/ for the
// Model Garden generateContent surface.
//
// LRO polling note: the operations collection
// (.../locations/{l}/operations/{id}) is intentionally not claimed here. The
// GKE handler, registered ahead of Vertex on the shared prefix, already owns
// it. This is safe because every Vertex mutation completes done-on-arrival with
// its result inlined (above), so a client never needs to poll. If a future
// non-done Vertex op is introduced, route operations through a shared
// per-location operations handler before relying on polling.
package vertexai

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

const (
	pathPrefix       = "/v1/projects/"
	publishersPrefix = "/v1/publishers/"
	v1beta1Prefix    = "/v1beta1/projects/"
	publishersColl   = "publishers"
	endpointsColl    = "endpoints"
	datasetsColl     = "datasets"
	modelsColl       = "models"
	locationsSeg     = "locations"
	maxBodyBytes     = 6 << 20

	actionCancel                = "cancel"
	actionGenerateContent       = "generateContent"
	actionStreamGenerateContent = "streamGenerateContent"
	actionCountTokens           = "countTokens"
)

// vertexCollections are the resource collections this handler serves. Listed
// explicitly so it never shadows the sibling functions/instances/clusters
// handlers on the shared locations prefix.
//
//nolint:gochecknoglobals // immutable routing set shared by Matches and dispatch
var vertexCollections = map[string]bool{
	datasetsColl: true, modelsColl: true, endpointsColl: true,
	"customJobs": true, "batchPredictionJobs": true,
	"hyperparameterTuningJobs": true, "trainingPipelines": true,
	"pipelineJobs": true, "tuningJobs": true, "cachedContents": true,
	"featurestores": true, "featureGroups": true, "featureOnlineStores": true,
	"indexes": true, "indexEndpoints": true, "metadataStores": true,
	"tensorboards": true, "schedules": true, "notebookRuntimes": true,
	"notebookRuntimeTemplates": true,
}

// collectionHandler serves one Vertex collection's requests.
type collectionHandler func(http.ResponseWriter, *http.Request, *vPath)

// Handler serves Vertex AI REST requests against a vertexai driver.
type Handler struct {
	svc    driver.VertexAI
	routes map[string]collectionHandler
}

// New returns a Vertex AI handler backed by svc.
func New(svc driver.VertexAI) *Handler {
	h := &Handler{svc: svc}
	h.routes = map[string]collectionHandler{
		modelsColl:                 h.serveModels,
		endpointsColl:              h.serveEndpoints,
		datasetsColl:               h.serveDatasets,
		"customJobs":               h.serveCustomJobs,
		"batchPredictionJobs":      h.serveBatchPredictionJobs,
		"hyperparameterTuningJobs": h.serveHyperparameterTuningJobs,
		"trainingPipelines":        h.serveTrainingPipelines,
		"pipelineJobs":             h.servePipelineJobs,
		"tuningJobs":               h.serveTuningJobs,
		"cachedContents":           h.serveCachedContents,
		"featurestores":            h.serveFeaturestores,
		"featureGroups":            h.serveFeatureGroups,
		"featureOnlineStores":      h.serveFeatureOnlineStores,
		"indexes":                  h.serveIndexes,
		"indexEndpoints":           h.serveIndexEndpoints,
		"metadataStores":           h.serveMetadataStores,
		"tensorboards":             h.serveTensorboards,
		"schedules":                h.serveSchedules,
		"notebookRuntimes":         h.serveNotebookRuntimes,
		"notebookRuntimeTemplates": h.serveNotebookRuntimeTemplates,
	}

	return h
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts the Vertex collection URLs and the publishers generateContent
// surface.
func (*Handler) claims(r *http.Request) bool {
	if sharedpath.Yield(r, sharedpath.AIPlatform, sharedpath.IntrusionDetection) {
		return false
	}

	if strings.HasPrefix(r.URL.Path, publishersPrefix) {
		return true
	}

	if _, _, ok := projectPublisherModel(r.URL.Path); ok {
		return true
	}

	tail, beta := strings.CutPrefix(r.URL.Path, v1beta1Prefix)
	if !beta {
		var ok bool
		if tail, ok = strings.CutPrefix(r.URL.Path, pathPrefix); !ok {
			return false
		}
	}

	parts := strings.Split(tail, "/")

	const idxScope, idxResource = 1, 3

	if len(parts) <= idxResource || parts[idxScope] != locationsSeg {
		return false
	}

	collection := stripAction(parts[idxResource])

	// v1beta1 serves only the collections routed for it, so the other
	// v1beta1 APIs on the shared prefix are left alone.
	if beta {
		return v1beta1Collections[collection]
	}

	return vertexCollections[collection]
}

// Routes declares the Vertex collections and publisher models and, shared, the
// endpoints and the collection verbs.
func (h *Handler) Routes() []server.Route {
	routes := sharedpath.Routes(sharedpath.AIPlatform, h.claims,
		publishersPrefix+"**",
		pathPrefix+"{project}/locations/{location}/"+publishersColl+"/**",
		v1beta1Prefix+"{project}/locations/{location}/"+publishersColl+"/**",
	)

	for _, c := range slices.Sorted(maps.Keys(vertexCollections)) {
		if c != endpointsColl {
			routes = append(routes, sharedpath.LocationRoutes(sharedpath.AIPlatform, h.claims, c)...)
		}
	}

	return append(routes,
		sharedpath.Shared(endpointsColl).Choose(sharedpath.AIPlatform, h.claims),
		sharedpath.CollectionVerbs().Choose(sharedpath.AIPlatform, h.claims),
	)
}

// v1beta1Collections are the Vertex collections also served under /v1beta1/,
// on the same handlers as v1 (the google-beta Terraform provider calls them).
//
//nolint:gochecknoglobals // immutable routing set
var v1beta1Collections = map[string]bool{endpointsColl: true}

// vPath is a parsed Vertex REST path.
type vPath struct {
	project    string
	location   string
	collection string
	name       string // full resource name when addressing a specific resource
	subRes     string // e.g. "features" / "featureViews" / "operations"
	subName    string
	action     string // ":predict", ":deployModel", ":upload", ... (no leading colon)
}

// parsePath splits a Vertex projects/locations URL.
func parsePath(urlPath string) (vPath, bool) {
	tail, ok := strings.CutPrefix(urlPath, v1beta1Prefix)
	if !ok {
		tail = strings.TrimPrefix(urlPath, pathPrefix)
	}

	parts := strings.Split(tail, "/")

	const (
		minParts    = 4
		idxProject  = 0
		idxLocation = 2
		idxResource = 3
		idxName     = 4
		idxSubRes   = 5
		idxSubName  = 6
	)

	if len(parts) < minParts {
		return vPath{}, false
	}

	p := vPath{project: parts[idxProject], location: parts[idxLocation]}
	p.collection, p.action = splitActionPair(parts[idxResource])

	if len(parts) > idxName {
		seg, act := splitActionPair(parts[idxName])
		p.name = "projects/" + p.project + "/locations/" + p.location + "/" + p.collection + "/" + seg

		if act != "" {
			p.action = act
		}
	}

	if len(parts) > idxSubRes {
		p.subRes, _ = splitActionPair(parts[idxSubRes])
	}

	if len(parts) > idxSubName {
		seg, act := splitActionPair(parts[idxSubName])
		p.subName = seg

		if act != "" {
			p.action = act
		}
	}

	return p, true
}

// stripAction returns a path segment without any ":action" suffix.
func stripAction(seg string) string {
	if i := strings.Index(seg, ":"); i >= 0 {
		return seg[:i]
	}

	return seg
}

// splitActionPair splits "seg:action" into ("seg", "action").
func splitActionPair(seg string) (name, action string) {
	if i := strings.Index(seg, ":"); i >= 0 {
		return seg[:i], seg[i+1:]
	}

	return seg, ""
}

// ServeHTTP dispatches Vertex requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, publishersPrefix) {
		h.servePublishers(w, r)

		return
	}

	if model, action, ok := projectPublisherModel(r.URL.Path); ok {
		h.servePublisherModel(w, r, model, action)

		return
	}

	p, ok := parsePath(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "notFound", "unsupported path: "+r.URL.Path)

		return
	}

	serve, ok := h.routes[p.collection]
	if !ok {
		writeError(w, http.StatusNotFound, "notFound", "unsupported collection: "+p.collection)

		return
	}

	serve(w, r, &p)
}
