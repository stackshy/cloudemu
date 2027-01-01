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
// Cloud SQL and GKE; the route narrows on the Vertex collection segment so this
// handler claims only its own URLs. It also claims /v1/publishers/ for the
// Model Garden generateContent surface.
//
// The operations collection (.../locations/{l}/operations/{id}) is not claimed
// here: the shared location-operations handler (server/gcp/lro) serves it from
// the provider's records and has OperationRenderer render the Vertex AI ones.
package vertexai

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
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

	featureGroupsColl    = "featureGroups"
	featuresColl         = "features"
	onlineStoresColl     = "featureOnlineStores"
	featureViewsColl     = "featureViews"
	featurestoresColl    = "featurestores"
	entityTypesColl      = "entityTypes"
	indexesColl          = "indexes"
	indexEndpointsColl   = "indexEndpoints"
	metadataStoresColl   = "metadataStores"
	tensorboardsColl     = "tensorboards"
	schedulesColl        = "schedules"
	runtimesColl         = "notebookRuntimes"
	runtimeTemplatesColl = "notebookRuntimeTemplates"

	locationsSeg = "locations"
	maxBodyBytes = 6 << 20

	actionCancel                = "cancel"
	actionGenerateContent       = "generateContent"
	actionStreamGenerateContent = "streamGenerateContent"
	actionCountTokens           = "countTokens"
)

// vertexCollections are the resource collections this handler serves. Listed
// explicitly so it never shadows the sibling functions/instances/clusters
// handlers on the shared locations prefix.
//
//nolint:gochecknoglobals // immutable routing set shared by the route and dispatch
var vertexCollections = map[string]bool{
	datasetsColl: true, modelsColl: true, endpointsColl: true,
	"customJobs": true, "batchPredictionJobs": true,
	"hyperparameterTuningJobs": true, "trainingPipelines": true,
	"pipelineJobs": true, "tuningJobs": true, "cachedContents": true,
	featurestoresColl: true, featureGroupsColl: true, onlineStoresColl: true,
	indexesColl: true, indexEndpointsColl: true, metadataStoresColl: true,
	tensorboardsColl: true, schedulesColl: true, runtimesColl: true,
	runtimeTemplatesColl: true,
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
		featurestoresColl:          h.serveFeaturestores,
		featureGroupsColl:          h.serveFeatureGroups,
		onlineStoresColl:           h.serveFeatureOnlineStores,
		indexesColl:                h.serveIndexes,
		indexEndpointsColl:         h.serveIndexEndpoints,
		metadataStoresColl:         h.serveMetadataStores,
		tensorboardsColl:           h.serveTensorboards,
		schedulesColl:              h.serveSchedules,
		runtimesColl:               h.serveNotebookRuntimes,
		runtimeTemplatesColl:       h.serveNotebookRuntimeTemplates,
	}

	return h
}

// claims accepts the Vertex collection URLs and the publishers generateContent
// surface.
func (*Handler) claims(r *http.Request) bool {
	if sharedpath.Yield(r, sharedpath.AIPlatform, sharedpath.IntrusionDetection) {
		return false
	}

	if strings.HasPrefix(r.URL.Path, publishersPrefix) || claimsSettings(r) {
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
		pathPrefix+"{project}/"+cacheConfigSeg,
		v1beta1Prefix+"{project}/"+cacheConfigSeg,
		pathPrefix+"{project}/locations/{location}/"+ragEngineConfigSeg,
		v1beta1Prefix+"{project}/locations/{location}/"+ragEngineConfigSeg,
	)

	for _, c := range slices.Sorted(maps.Keys(vertexCollections)) {
		if c != endpointsColl {
			routes = append(routes, sharedpath.LocationRoutes(sharedpath.AIPlatform, h.claims, c)...)
		}
	}

	return server.WithCodec(gcprest.OnePlatform, append(routes,
		sharedpath.Shared(endpointsColl).Choose(sharedpath.AIPlatform, h.claims),
		sharedpath.CollectionVerbs().Choose(sharedpath.AIPlatform, h.claims),
	))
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

	if project, location, ok := settingsRoute(r.URL.Path); ok {
		if location == "" {
			h.serveCacheConfig(w, r, project)
		} else {
			h.serveRAGEngineConfig(w, r, project, location)
		}

		return
	}

	p, ok := parsePath(r.URL.Path)
	if !ok {
		writeCErr(w, cerrors.New(cerrors.NotFound, "unsupported path: "+r.URL.Path))

		return
	}

	serve, ok := h.routes[p.collection]
	if !ok {
		writeCErr(w, cerrors.New(cerrors.NotFound, "unsupported collection: "+p.collection))

		return
	}

	serve(w, r, &p)
}
