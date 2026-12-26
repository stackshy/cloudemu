// Package apigateway implements the Amazon API Gateway REST API (v1) protocol
// as a server.Handler. It serves both the control plane (restJson1 under
// /restapis: RestApi -> Resource -> Method -> Integration -> Deployment ->
// Stage) and the data plane: a request to a deployed API's execute-api URL is
// routed by method+path to the matching integration, which invokes the target
// Lambda and returns its response.
//
// The data plane is reachable two ways, mirroring how clients address a
// deployed REST API:
//
//   - path form (LocalStack-style):
//     /restapis/{apiId}/{stage}/_user_request_/{resourcePath}
//   - host form: a Host of "{apiId}.execute-api.<...>" with path
//     /{stage}/{resourcePath}
//
// The "_user_request_" marker (and the execute-api host) disambiguate a data-
// plane request from the /restapis control plane. It MUST register before the
// S3 REST catch-all.
package apigateway

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
)

const (
	controlPrefix    = "/restapis"
	certsPrefix      = "/clientcertificates"
	accountPath      = "/account"
	tagsPrefix       = "/tags/"
	userRequestMark  = "_user_request_"
	executeAPIMarker = ".execute-api."
	contentTypeJSON  = "application/json"
	maxBodyBytes     = 6 << 20
)

// Sub-resource path segments under /restapis/{id}.
const (
	subResources   = "resources"
	subDeployments = "deployments"
	subStages      = "stages"
	subDocs        = "documentation"
)

// Control-plane path segment counts (after the /restapis prefix is stripped).
const (
	segsAPI         = 1 // {id}
	segsAPISub      = 2 // {id}/{resources|deployments|stages}
	segsAPISubItem  = 3 // {id}/{resources|stages}/{item}
	segsDocItem     = 4 // {id}/documentation/{parts|versions}/{item}
	segsMethod      = 5 // {id}/resources/{rid}/methods/{httpMethod}
	segsIntegration = 6 // {id}/resources/{rid}/methods/{httpMethod}/integration
	segsMethodResp  = 7 // {id}/resources/{rid}/methods/{httpMethod}/responses/{code}
	segsIntegResp   = 8 // {id}/resources/{rid}/methods/{httpMethod}/integration/responses/{code}
)

// Handler serves API Gateway requests against a driver.
type Handler struct {
	ag driver.APIGateway
	// dataPlaneOnly restricts Matches to API invocations. The server registers one
	// such handler ahead of the query-protocol handlers.
	dataPlaneOnly bool
}

// New returns an API Gateway handler backed by d.
func New(d driver.APIGateway) *Handler {
	return &Handler{ag: d}
}

// NewDataPlane returns a handler that claims only API invocations (an execute-api
// Host, a /_user_request_/ path or a registered custom domain). Registered ahead
// of the query-protocol handlers it keeps form-encoded invocations from being
// mistaken for their requests; the full handler registered later serves the
// control plane.
func NewDataPlane(d driver.APIGateway) *Handler {
	return &Handler{ag: d, dataPlaneOnly: true}
}

// Matches claims control-plane requests under /restapis and data-plane requests
// addressed to an execute-api host. It must register before S3's REST catch-all;
// an S3 bucket literally named "restapis" would be shadowed (documented, and not
// a real bucket name).
func (h *Handler) Matches(r *http.Request) bool {
	p := r.URL.Path

	if h.dataPlaneOnly {
		return h.isInvocation(r)
	}

	return ownsControlPath(p) || strings.Contains(r.Host, executeAPIMarker) || h.isCustomDomain(r)
}

// Route groups shared with the HTTP API (v2) data plane, which registers
// first: whether a request is an HTTP API's or a REST API's shows only in
// stored state.
const (
	groupExecuteAPI   = "execute-api"
	groupCustomDomain = "custom-domain"
)

// Routes declares the invocations for the data plane (NewDataPlane) and the
// control plane paths for the full handler. An execute-api host is a REST
// API's when the HTTP API data plane declines it, so this data plane is that
// group's fallback; a host is a custom domain only when one is registered.
func (h *Handler) Routes() []server.Route {
	if h.dataPlaneOnly {
		return []server.Route{
			{
				Service: invokeService, Group: groupExecuteAPI,
				Match: server.Match{Hosts: []string{"*" + executeAPIMarker + "*"}}, Owns: isHostDataPlane,
			},
			{Service: invokeService, Group: groupCustomDomain, Match: server.Match{Hosts: []string{"*"}}, Probe: h.isCustomDomain},
			{
				Service: invokeService,
				Match:   server.Match{Template: controlPrefix + "/{api}/{stage}/" + userRequestMark + "/**"},
				Owns:    isPathDataPlane,
			},
		}
	}

	routes := []server.Route{}
	for _, p := range []string{controlPrefix, certsPrefix, accountPath, apiKeysPrefix, usagePlansPrefix, domainNamesPrefix, vpcLinksPrefix} {
		routes = append(routes, server.Route{Service: controlService, Match: server.Match{PathPrefix: p}, Owns: isControlRequest})
	}

	// /tags is shared with other services, so a tag call is a predicate the
	// router tries in declared order.
	return append(routes, server.Route{Service: controlService, Owns: isControlRequest})
}

// SigV4 signing names of the control plane and of API invocation.
const (
	controlService = "apigateway"
	invokeService  = "execute-api"
)

// isControlRequest reports whether r is addressed to a control-plane path.
func isControlRequest(r *http.Request) bool {
	return ownsControlPath(r.URL.Path)
}

// ownsControlPath reports whether p is a control-plane path of this service.
func ownsControlPath(p string) bool {
	return strings.HasPrefix(p, controlPrefix) || p == certsPrefix || strings.HasPrefix(p, certsPrefix+"/") ||
		p == accountPath || ownsTagsPath(p) || ownsAccountPath(p)
}

// ServeHTTP dispatches to the data plane (execute-api host or a _user_request_
// path) or the control plane.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case h.isInvocation(r):
		h.serveInvocation(w, r, nil)
	case r.URL.Path == accountPath:
		h.serveAccount(w, r)
	case r.URL.Path == certsPrefix || strings.HasPrefix(r.URL.Path, certsPrefix+"/"):
		h.serveClientCertificates(w, r, strings.Trim(strings.TrimPrefix(r.URL.Path, certsPrefix), "/"))
	case strings.HasPrefix(r.URL.Path, tagsPrefix):
		h.serveTags(w, r, strings.TrimPrefix(r.URL.Path, tagsPrefix))
	case ownsAccountPath(r.URL.Path):
		h.serveAccountResource(w, r)
	default:
		h.serveControlPlane(w, r)
	}
}

// PublicRequest reports whether r is an API invocation the caller need not sign:
// every one except a call to an AWS_IAM method. Control-plane requests always
// need SigV4.
func (h *Handler) PublicRequest(r *http.Request) bool {
	if !h.isInvocation(r) {
		return false
	}

	authType, _, ok := h.invokeAuthorization(r)

	return !ok || authType != authTypeIAM
}

// isHostDataPlane reports a request addressed to an execute-api host.
func isHostDataPlane(r *http.Request) bool {
	return strings.Contains(r.Host, executeAPIMarker)
}

// isPathDataPlane reports a /restapis/{apiId}/{stage}/_user_request_/ invoke.
// Only that exact shape counts: an S3 key such as logs/_user_request_/a.txt must
// still reach S3.
func isPathDataPlane(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, controlPrefix)
	if !ok {
		return false
	}

	// {apiId}/{stage}/_user_request_[/...]
	segs := strings.SplitN(strings.TrimPrefix(rest, "/"), "/", pathDataPlaneSegs)

	return len(segs) >= pathDataPlaneSegs-1 && segs[0] != "" && segs[1] != "" && segs[2] == userRequestMark
}

// pathDataPlaneSegs is how many leading segments identify a path-style invoke.
const pathDataPlaneSegs = 4

// serveControlPlane routes the restJson1 management API under /restapis.
func (h *Handler) serveControlPlane(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, controlPrefix)
	rest = strings.Trim(rest, "/")

	if rest == "" {
		h.serveCollection(w, r)
		return
	}

	segs := strings.Split(rest, "/")
	switch len(segs) {
	case segsAPI:
		h.serveAPI(w, r, segs[0])
	case segsAPISub:
		h.serveAPISub(w, r, segs[0], segs[1])
	case segsAPISubItem:
		h.serveAPISubItem(w, r, segs)
	case segsDocItem:
		h.serveDocItem(w, r, segs)
	case segsMethod:
		h.serveMethodOrExport(w, r, segs)
	case segsIntegration:
		h.serveIntegration(w, r, segs)
	case segsMethodResp:
		h.serveMethodResponse(w, r, segs)
	case segsIntegResp:
		h.serveIntegrationResponse(w, r, segs)
	default:
		writeError(w, http.StatusNotFound, "NotFoundException", "unsupported API Gateway path")
	}
}

// serveMethodOrExport routes the five-segment paths: a method of a resource, or
// the export of a stage ({id}/stages/{stage}/exports/{type}).
func (h *Handler) serveMethodOrExport(w http.ResponseWriter, r *http.Request, segs []string) {
	if segs[1] == subStages {
		h.serveExport(w, r, segs)

		return
	}

	h.serveMethod(w, r, segs)
}

// serveCollection handles /restapis: GET=GetRestApis, POST=CreateRestApi.
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		apis, err := h.ag.GetRestAPIs(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}

		out := listRestAPIsResponse{Item: make([]restAPIResponse, 0, len(apis))}
		for i := range apis {
			out.Item = append(out.Item, toRestAPIResponse(&apis[i]))
		}

		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
		if r.URL.Query().Get("mode") == "import" {
			h.serveRestAPIImport(w, r, "")
			return
		}

		h.createRestAPI(w, r)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) createRestAPI(w http.ResponseWriter, r *http.Request) {
	var req createRestAPIRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	in := driver.CreateRestAPIInput{
		Name: req.Name, Description: req.Description, Version: req.Version,
		APIKeySource: req.APIKeySource, Tags: req.Tags, BinaryMediaTypes: req.BinaryMediaTypes,
		DisableExecuteAPIEndpoint: req.DisableExecuteAPIEndpoint,
		MinimumCompressionSize:    req.MinimumCompressionSize, Policy: req.Policy,
	}
	if req.EndpointConfiguration != nil {
		in.EndpointConfigurationTypes = req.EndpointConfiguration.Types
	}

	api, err := h.ag.CreateRestAPI(r.Context(), &in)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, toRestAPIResponse(api))
}

// serveAPI handles /restapis/{id}: GET=GetRestApi, PATCH=UpdateRestApi,
// DELETE=DeleteRestApi.
func (h *Handler) serveAPI(w http.ResponseWriter, r *http.Request, id string) {
	if servePatch(w, r,
		func(ops []driver.PatchOperation) (*driver.RestAPI, error) {
			return h.ag.UpdateRestAPI(r.Context(), id, ops)
		},
		toRestAPIResponse,
	) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.serveRestAPIImport(w, r, id)
	case http.MethodGet:
		api, err := h.ag.GetRestAPI(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, toRestAPIResponse(api))
	case http.MethodDelete:
		if err := h.ag.DeleteRestAPI(r.Context(), id); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	default:
		writeMethodNotAllowed(w)
	}
}

// servePatch handles the PATCH verb shared by every Update* route: it decodes
// the patchOperations body, applies it via update, and renders the result. It
// reports whether it handled the request (true for any PATCH); a non-PATCH
// request is left for the caller's own verb switch.
func servePatch[T, R any](
	w http.ResponseWriter, r *http.Request,
	update func(ops []driver.PatchOperation) (T, error), render func(T) R,
) bool {
	if r.Method != http.MethodPatch {
		return false
	}

	var req patchRequest
	if !decodeJSON(w, r, &req) {
		return true
	}

	v, err := update(toPatchOps(req.PatchOperations))
	if err != nil {
		writeErr(w, err)
		return true
	}

	writeJSON(w, http.StatusOK, render(v))

	return true
}

// serveAPISub handles /restapis/{id}/{resources|deployments|stages}.
func (h *Handler) serveAPISub(w http.ResponseWriter, r *http.Request, id, sub string) {
	switch sub {
	case subResources:
		h.getResources(w, r, id)
	case subDeployments:
		h.serveDeployments(w, r, id)
	case subStages:
		h.serveStages(w, r, id)
	default:
		if !h.serveAPIChild(w, r, id, sub, "") {
			writeError(w, http.StatusNotFound, "NotFoundException", "unsupported API Gateway path")
		}
	}
}

// serveDeployments handles /restapis/{id}/deployments: GET=GetDeployments,
// POST=CreateDeployment.
func (h *Handler) serveDeployments(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getDeployments(w, r, id)
	case http.MethodPost:
		h.createDeployment(w, r, id)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveStages handles /restapis/{id}/stages: GET=GetStages, POST=CreateStage.
func (h *Handler) serveStages(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getStages(w, r, id)
	case http.MethodPost:
		h.createStage(w, r, id)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveAPISubItem handles /restapis/{id}/resources/{resourceId},
// /restapis/{id}/deployments/{deploymentId} and /restapis/{id}/stages/{stageName}.
func (h *Handler) serveAPISubItem(w http.ResponseWriter, r *http.Request, segs []string) {
	id, sub, item := segs[0], segs[1], segs[2]

	switch sub {
	case subResources:
		h.serveResourceItem(w, r, id, item)
	case subDeployments:
		h.serveDeploymentItem(w, r, id, item)
	case subStages:
		h.serveStageItem(w, r, id, item)
	case subDocs:
		h.serveDocCollection(w, r, id, item)
	default:
		if !h.serveAPIChild(w, r, id, sub, item) {
			writeError(w, http.StatusNotFound, "NotFoundException", "unsupported API Gateway path")
		}
	}
}

func (h *Handler) getResources(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	resources, err := h.ag.GetResources(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	render := resourceRenderer(r)

	out := listResourcesResponse{Item: make([]resourceResponse, 0, len(resources))}
	for i := range resources {
		out.Item = append(out.Item, render(&resources[i]))
	}

	writeJSON(w, http.StatusOK, out)
}

// serveResourceItem handles /restapis/{id}/resources/{resourceId}:
// GET=GetResource, POST=CreateResource (child under {resourceId}),
// PATCH=UpdateResource.
func (h *Handler) serveResourceItem(w http.ResponseWriter, r *http.Request, id, resourceID string) {
	if servePatch(w, r,
		func(ops []driver.PatchOperation) (*driver.Resource, error) {
			return h.ag.UpdateResource(r.Context(), id, resourceID, ops)
		},
		toResourceResponse,
	) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		res, err := h.ag.GetResource(r.Context(), id, resourceID)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, resourceRenderer(r)(res))
	case http.MethodPost:
		var req createResourceRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		res, err := h.ag.CreateResource(r.Context(), id, resourceID, req.PathPart)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toResourceResponse(res))
	case http.MethodDelete:
		if err := h.ag.DeleteResource(r.Context(), id, resourceID); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveMethod handles /restapis/{id}/resources/{rid}/methods/{httpMethod}:
// PUT=PutMethod, GET=GetMethod, PATCH=UpdateMethod.
func (h *Handler) serveMethod(w http.ResponseWriter, r *http.Request, segs []string) {
	id, resourceID, httpMethod := segs[0], segs[2], segs[4]

	if servePatch(w, r,
		func(ops []driver.PatchOperation) (*driver.Method, error) {
			return h.ag.UpdateMethod(r.Context(), id, resourceID, httpMethod, ops)
		},
		toMethodResponse,
	) {
		return
	}

	switch r.Method {
	case http.MethodPost:
		h.testInvokeMethod(w, r, segs)
	case http.MethodPut:
		var req putMethodRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		mth, err := h.ag.PutMethod(r.Context(), id, resourceID, httpMethod, driver.PutMethodInput{
			AuthorizationType: req.AuthorizationType, APIKeyRequired: req.APIKeyRequired,
			OperationName: req.OperationName, RequestParameters: req.RequestParameters,
			RequestModels: req.RequestModels, AuthorizerID: req.AuthorizerID,
			RequestValidatorID: req.RequestValidatorID, AuthorizationScopes: req.AuthorizationScopes,
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toMethodResponse(mth))
	case http.MethodGet:
		mth, err := h.ag.GetMethod(r.Context(), id, resourceID, httpMethod)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, toMethodResponse(mth))
	case http.MethodDelete:
		if err := h.ag.DeleteMethod(r.Context(), id, resourceID, httpMethod); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveIntegration handles
// /restapis/{id}/resources/{rid}/methods/{httpMethod}/integration:
// PUT=PutIntegration, GET=GetIntegration.
func (h *Handler) serveIntegration(w http.ResponseWriter, r *http.Request, segs []string) {
	if segs[5] != segIntegration {
		writeError(w, http.StatusNotFound, "NotFoundException", "unsupported API Gateway path")
		return
	}

	id, resourceID, httpMethod := segs[0], segs[2], segs[4]

	if servePatch(w, r,
		func(ops []driver.PatchOperation) (*driver.Integration, error) {
			return h.ag.UpdateIntegration(r.Context(), id, resourceID, httpMethod, ops)
		},
		toIntegrationResponse,
	) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		var req putIntegrationRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		ig, err := h.ag.PutIntegration(r.Context(), id, resourceID, httpMethod, driver.PutIntegrationInput{
			Type: req.Type, IntegrationHTTPMethod: req.IntegrationHTTPMethod,
			URI: req.URI, PassthroughBehavior: req.PassthroughBehavior,
			TimeoutInMillis: req.TimeoutInMillis, Credentials: req.Credentials,
			RequestParameters: req.RequestParameters, RequestTemplates: req.RequestTemplates,
			ContentHandling: req.ContentHandling, CacheNamespace: req.CacheNamespace,
			CacheKeyParameters: req.CacheKeyParameters, ConnectionType: req.ConnectionType, ConnectionID: req.ConnectionID,
		})
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusCreated, toIntegrationResponse(ig))
	case http.MethodGet:
		ig, err := h.ag.GetIntegration(r.Context(), id, resourceID, httpMethod)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, toIntegrationResponse(ig))
	case http.MethodDelete:
		if err := h.ag.DeleteIntegration(r.Context(), id, resourceID, httpMethod); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) getDeployments(w http.ResponseWriter, r *http.Request, id string) {
	deps, err := h.ag.GetDeployments(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listDeploymentsResponse{Item: make([]deploymentResponse, 0, len(deps))}
	for i := range deps {
		out.Item = append(out.Item, toDeploymentResponse(&deps[i]))
	}

	writeJSON(w, http.StatusOK, out)
}

// serveDeploymentItem handles /restapis/{id}/deployments/{deploymentId}:
// GET=GetDeployment, PATCH=UpdateDeployment, DELETE=DeleteDeployment.
func (h *Handler) serveDeploymentItem(w http.ResponseWriter, r *http.Request, id, deploymentID string) {
	render := toDeploymentResponse
	if r.Method == http.MethodGet && hasEmbed(r, "apisummary") {
		render = toDeploymentSummaryResponse
	}

	serveItem(w, r,
		func(ops []driver.PatchOperation) (*driver.Deployment, error) {
			return h.ag.UpdateDeployment(r.Context(), id, deploymentID, ops)
		},
		func() (*driver.Deployment, error) { return h.ag.GetDeployment(r.Context(), id, deploymentID) },
		func() error { return h.ag.DeleteDeployment(r.Context(), id, deploymentID) },
		render,
	)
}

// resourceRenderer picks the resource rendering a GetResource(s) request asks
// for: full methods under embed=methods, method names only otherwise.
func resourceRenderer(r *http.Request) func(*driver.Resource) resourceResponse {
	if hasEmbed(r, "methods") {
		return toEmbeddedResourceResponse
	}

	return toResourceResponse
}

// hasEmbed reports whether the request's embed query parameter (repeated or
// comma-separated) names want.
func hasEmbed(r *http.Request, want string) bool {
	for _, v := range r.URL.Query()["embed"] {
		for _, e := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(e), want) {
				return true
			}
		}
	}

	return false
}

func (h *Handler) createDeployment(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var req createDeploymentRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	dep, err := h.ag.CreateDeployment(r.Context(), id, driver.CreateDeploymentInput{
		StageName: req.StageName, StageDescription: req.StageDescription,
		Description: req.Description, Variables: req.Variables,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, toDeploymentResponse(dep))
}

func (h *Handler) createStage(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var req createStageRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	st, err := h.ag.CreateStage(r.Context(), id, driver.CreateStageInput{
		StageName: req.StageName, DeploymentID: req.DeploymentID,
		Description: req.Description, Variables: req.Variables,
		DocumentationVersion: req.DocumentationVersion, Tags: req.Tags, TracingEnabled: req.TracingEnabled,
		CacheClusterEnabled: req.CacheClusterEnabled, CacheClusterSize: req.CacheClusterSize,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, toStageResponse(st))
}

func (h *Handler) getStages(w http.ResponseWriter, r *http.Request, id string) {
	stages, err := h.ag.GetStages(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listStagesResponse{Item: make([]stageResponse, 0, len(stages))}
	for i := range stages {
		out.Item = append(out.Item, toStageResponse(&stages[i]))
	}

	writeJSON(w, http.StatusOK, out)
}

// serveStageItem handles /restapis/{id}/stages/{stageName}: GET=GetStage,
// PATCH=UpdateStage, DELETE=DeleteStage.
func (h *Handler) serveStageItem(w http.ResponseWriter, r *http.Request, id, stageName string) {
	serveItem(w, r,
		func(ops []driver.PatchOperation) (*driver.Stage, error) {
			return h.ag.UpdateStage(r.Context(), id, stageName, ops)
		},
		func() (*driver.Stage, error) { return h.ag.GetStage(r.Context(), id, stageName) },
		func() error { return h.ag.DeleteStage(r.Context(), id, stageName) },
		toStageResponse,
	)
}

// serveItem handles the PATCH/GET/DELETE-one shape shared by the deployment and
// stage item routes: PATCH applies update(), GET renders get()'s result, DELETE
// calls del(), and any other method is rejected.
func serveItem[T, R any](
	w http.ResponseWriter, r *http.Request,
	update func(ops []driver.PatchOperation) (T, error),
	get func() (T, error), del func() error, render func(T) R,
) {
	if servePatch(w, r, update, render) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		v, err := get()
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, render(v))
	case http.MethodDelete:
		if err := del(); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	default:
		writeMethodNotAllowed(w)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "BadRequestException", err.Error())
		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "BadRequestException", "method not allowed")
}

func writeError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg, "Message": msg})
}

func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NotFoundException", msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "ConflictException", msg)
	case cerrors.IsInvalidArgument(err), cerrors.IsFailedPrecondition(err):
		writeError(w, http.StatusBadRequest, "BadRequestException", msg)
	default:
		writeError(w, http.StatusInternalServerError, "ApiGatewayException", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return "apigateway" }
