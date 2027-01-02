// Package deployments serves the Azure Resource Manager deployments API
// (Microsoft.Resources/deployments) at resource-group and subscription scope,
// the surface behind az deployment group/sub, Bicep,
// azurerm_resource_group_template_deployment, azurerm_subscription_template_deployment
// and armresources.DeploymentsClient.
//
// Coverage (api-version 2019-10-01 and later):
//
//	PUT    .../deployments/{name}                          : CreateOrUpdate
//	GET    .../deployments/{name}                          : Get
//	HEAD   .../deployments/{name}                          : CheckExistence
//	DELETE .../deployments/{name}                          : Delete
//	GET    .../deployments                                 : ListByResourceGroup
//	POST   .../deployments/{name}/validate                 : Validate
//	POST   .../deployments/{name}/whatIf                   : WhatIf
//	POST   .../deployments/{name}/exportTemplate           : ExportTemplate
//	POST   .../deployments/{name}/cancel                   : Cancel
//	GET    .../deployments/{name}/operations[/{id}]        : deployment operations
//	GET    .../deployments/{name}/operationStatuses/{id}   : Azure-AsyncOperation poll
//
// A deployment is evaluated by server/azure/deployments/template and each of its
// resources is created by sending its PUT through the same ARM router the
// caller used, so the deployed resources are real and readable through their
// own endpoints, and resource-group, lock and authentication rules apply to
// them exactly as they do to a direct call. Deployments run to completion
// inside the PUT, so the first response already carries the terminal
// provisioningState. Incremental and, at resource-group scope, Complete mode
// are supported.
package deployments

import (
	"net/http"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/operations"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	rpdriver "github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

const (
	providerNamespace = "Microsoft.Resources"
	providersSegment  = "providers"
	deploymentType    = providerNamespace + "/deployments"

	calculateTemplateHashSegment = "calculateTemplateHash"
	calculateTemplateHashPath    = "/" + providersSegment + "/" + providerNamespace + "/" + calculateTemplateHashSegment

	codeNotImplemented   = "NotImplemented"
	codeInvalidContent   = "InvalidRequestContent"
	codeDeploymentFailed = "DeploymentFailed"

	pageSize = 100
)

// Backend is what the handler needs of the deployment provider: the deployment
// operations, and the lookups the engine makes while it runs one.
type Backend interface {
	driver.Deployments
	driver.History
	driver.Rules
}

// Handler serves resource-group deployments.
type Handler struct {
	store     Backend
	tenant    string
	router    http.Handler
	now       func() time.Time
	registrar Registrar
	// catalog backs providers() in templates; nil makes providers() fail.
	catalog Catalog
}

// Registrar registers a provider namespace for a subscription, as ARM does for
// the namespaces of the resources a deployment creates.
// The providers API handler implements it.
type Registrar interface {
	Register(subscription, namespace string)
}

// Catalog is the resource provider catalog templates read through providers():
// the namespaces, their resource types and the api-versions Azure publishes for
// each. The providers API handler implements it.
type Catalog interface {
	GetProvider(namespace string) (*rpdriver.Provider, bool)
}

// New returns a deployments handler over store that registers namespaces with
// registrar, when there is one. tenantID is what subscription().tenantId
// evaluates to; clock dates deployments and utcNow().
func New(store Backend, tenantID string, registrar Registrar, clock config.Clock) *Handler {
	return &Handler{store: store, tenant: tenantID, now: clock.Now, registrar: registrar}
}

// SetRouter installs the ARM router that deployed resources are created
// through. Until it is set, a deployment of any resource fails.
func (h *Handler) SetRouter(router http.Handler) { h.router = router }

// SetCatalog installs the resource provider catalog providers() reads. Until it
// is set, a template that calls providers() fails.
func (h *Handler) SetCatalog(catalog Catalog) { h.catalog = catalog }

// route is a parsed deployments request path. rg is empty for a deployment at
// subscription scope, and sub too for the listing of the tenant.
type route struct {
	sub, rg, name, action, id string
	// depth is the number of path segments from the "deployments" segment on,
	// which tells a collection, a deployment, an action and an action-with-id
	// apart at either scope.
	depth int
}

const (
	depthCollection = 1
	depthItem       = 2
	depthAction     = 3
	depthActionID   = 4
)

// Path positions of the "deployments" segment in the provider form:
// /subscriptions/{sub}/providers/Microsoft.Resources/deployments and
// /subscriptions/{sub}/resourcegroups/{rg}/providers/Microsoft.Resources/deployments.
const (
	subCollectionIdx    = 4
	rgCollectionIdx     = 6
	tenantCollectionLen = 3
)

// parseRoute recognizes a deployments path at resource-group or subscription
// scope. The operations API addresses a deployment without the provider
// segment (.../resourcegroups/{rg}/deployments/{name}/operations and
// /subscriptions/{sub}/deployments/{name}/operations); that form is normalized
// to the provider form first.
func parseRoute(urlPath string) (*route, bool) {
	p := strings.Split(strings.Trim(urlPath, "/"), "/")

	if isTenantCollection(p) {
		return &route{depth: depthCollection}, true
	}

	const (
		rgWithoutProvider  = 5
		subWithoutProvider = 3
	)

	switch {
	case len(p) >= rgWithoutProvider && strings.EqualFold(p[4], "deployments") && strings.EqualFold(p[2], "resourcegroups"):
		p = append(p[:4:4], append([]string{providersSegment, providerNamespace}, p[4:]...)...)
	case len(p) >= subWithoutProvider && strings.EqualFold(p[2], "deployments"):
		p = append(p[:2:2], append([]string{providersSegment, providerNamespace}, p[2:]...)...)
	}

	if len(p) <= subCollectionIdx || !strings.EqualFold(p[0], "subscriptions") {
		return nil, false
	}

	rt := &route{sub: p[1]}
	idx := subCollectionIdx

	switch {
	case isSubscriptionPrefix(p):
	case len(p) > rgCollectionIdx && isResourceGroupPrefix(p):
		rt.rg, idx = p[3], rgCollectionIdx
	default:
		return nil, false
	}

	rt.depth = len(p) - idx
	if rt.depth > depthActionID {
		return nil, false
	}

	segs := [...]*string{&rt.name, &rt.action, &rt.id}
	for i, s := range p[idx+1:] {
		*segs[i] = s
	}

	return rt, true
}

func isSubscriptionPrefix(p []string) bool {
	return strings.EqualFold(p[2], providersSegment) && strings.EqualFold(p[3], providerNamespace) &&
		strings.EqualFold(p[4], "deployments")
}

func isResourceGroupPrefix(p []string) bool {
	return strings.EqualFold(p[2], "resourcegroups") && strings.EqualFold(p[4], providersSegment) &&
		strings.EqualFold(p[5], providerNamespace) && strings.EqualFold(p[6], "deployments")
}

// isTenantCollection reports /providers/Microsoft.Resources/deployments. Only
// the listing is served: nothing can be deployed at tenant scope yet, so it is
// always empty.
func isTenantCollection(p []string) bool {
	return len(p) == tenantCollectionLen && strings.EqualFold(p[0], providersSegment) && strings.EqualFold(p[1], providerNamespace) &&
		strings.EqualFold(p[2], "deployments")
}

// isCalculateTemplateHashPath reports the provider-wide template hash action.
// ARM provider paths are case-insensitive, while Match.Template literals are
// case-sensitive, so claims and dispatch use this check directly.
func isCalculateTemplateHashPath(urlPath string) bool {
	p := strings.Split(strings.Trim(urlPath, "/"), "/")

	return len(p) == tenantCollectionLen && strings.EqualFold(p[0], providersSegment) &&
		strings.EqualFold(p[1], providerNamespace) && strings.EqualFold(p[2], calculateTemplateHashSegment)
}

// subscriptionScope reports a deployment at subscription scope.
func (rt *route) subscriptionScope() bool { return rt.rg == "" }

// scopePath is the path up to /providers for the scope, spelling the resource
// group segment as groupWord (ARM echoes both cases in different places).
func scopePath(sub, rg, groupWord string) string {
	if rg == "" {
		return "/subscriptions/" + sub
	}

	return "/subscriptions/" + sub + "/" + groupWord + "/" + rg
}

// base is the path of the deployment itself.
func (rt *route) base(groupWord string) string {
	return scopePath(rt.sub, rt.rg, groupWord) + "/providers/" + deploymentType + "/" + rt.name
}

// claims accepts deployments requests at resource-group and subscription
// scope, the provider-wide calculateTemplateHash action, and the
// provider-less deployment paths. It excludes operation polls, which are not
// the handler's.
func (*Handler) claims(r *http.Request) bool {
	if isCalculateTemplateHashPath(r.URL.Path) {
		return true
	}

	_, ok := parseRoute(r.URL.Path)
	return ok && !operations.IsPollPath(r.URL.Path)
}

// Routes declares the deployments resource type and the provider-less
// deployment paths ARM also accepts, which are a shape the router tries in
// declared order.
func (h *Handler) Routes() []server.Route {
	routes := server.ARMRoutes(providerNamespace, h.claims, "deployments")
	routes = append(routes,
		server.Route{
			Service: providerNamespace, Match: server.Match{Template: calculateTemplateHashPath},
			Owns: h.claims, APIVersion: server.APIVersionDated,
		},
		server.Route{Service: providerNamespace, Owns: h.claims, APIVersion: server.APIVersionDated})

	return server.WithCodec(azurearm.ARM, routes)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isCalculateTemplateHashPath(r.URL.Path) {
		h.calculateTemplateHash(w, r)
		return
	}

	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "unknown deployments path"))
		return
	}

	switch rt.depth {
	case depthCollection:
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}

		h.list(w, r, rt)
	case depthItem:
		h.serveItem(w, r, rt)
	default:
		h.serveAction(w, r, rt)
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}

func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodPut:
		h.put(w, r, rt)
	case http.MethodGet:
		h.get(w, r, rt)
	case http.MethodHead:
		h.head(w, r, rt)
	case http.MethodDelete:
		h.remove(w, r, rt)
	default:
		methodNotAllowed(w)
	}
}

// action is one sub-operation of a deployment: the HTTP method and path depth
// it answers (0 for any depth), and its handler.
type action struct {
	method string
	depth  int
	serve  func(h *Handler, w http.ResponseWriter, r *http.Request, rt *route)
}

// actions maps a lower-case action segment to its handler.
//
//nolint:gochecknoglobals // read-only routing table
var actions = map[string]action{
	"validate":       {http.MethodPost, depthAction, (*Handler).validate},
	"whatif":         {http.MethodPost, depthAction, (*Handler).startWhatIf},
	"exporttemplate": {http.MethodPost, depthAction, (*Handler).exportTemplate},
	"cancel":         {http.MethodPost, depthAction, (*Handler).cancel},
	"operations":     {http.MethodGet, 0, (*Handler).operations},
}

func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rt *route) {
	a, ok := actions[strings.ToLower(rt.action)]
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType,
			"The resource type 'deployments/"+rt.action+"' could not be found for api version of the deployments API."))

		return
	}

	if r.Method != a.method || (a.depth != 0 && rt.depth != a.depth) {
		methodNotAllowed(w)
		return
	}

	a.serve(h, w, r, rt)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, rt *route) {
	d, ok := h.stored(w, r, rt)
	if !ok {
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, render(d))
}

// stored reads the deployment the route names. When it cannot, it writes the
// error and reports false.
func (h *Handler) stored(w http.ResponseWriter, r *http.Request, rt *route) (*driver.Deployment, bool) {
	d, err := h.store.GetDeployment(r.Context(), rt.sub, rt.rg, rt.name)

	switch {
	case cerrors.IsNotFound(err):
		notFound(w, rt)
		return nil, false
	case err != nil:
		azurearm.WriteCErr(w, err)
		return nil, false
	}

	return d, true
}

func notFound(w http.ResponseWriter, rt *route) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonDeploymentNotFound,
		"Deployment '"+rt.name+"' could not be found."))
}

func (h *Handler) head(w http.ResponseWriter, r *http.Request, rt *route) {
	_, err := h.store.GetDeployment(r.Context(), rt.sub, rt.rg, rt.name)

	switch {
	case cerrors.IsNotFound(err):
		w.WriteHeader(azurearm.Errors().Codes[cerrors.NotFound].Status)
	case err != nil:
		azurearm.WriteCErr(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// remove deletes a deployment record (never the resources it created). It
// answers 202 with a Location the SDK polls, and 204 when there is nothing to
// delete.
func (h *Handler) remove(w http.ResponseWriter, r *http.Request, rt *route) {
	existed, err := h.store.DeleteDeployment(r.Context(), rt.sub, rt.rg, rt.name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if !existed {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, rt *route) {
	all, err := h.store.ListDeployments(r.Context(), rt.sub, rt.rg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if state := provisioningStateFilter(r.URL.Query().Get("$filter")); state != "" {
		kept := all[:0]

		for i := range all {
			if strings.EqualFold(all[i].ProvisioningState, state) {
				kept = append(kept, all[i])
			}
		}

		all = kept
	}

	items, next := azurearm.Paginate(r, all, pageSize)
	out := page[resourceBody]{Value: make([]resourceBody, 0, len(items)), NextLink: next}

	for i := range items {
		out.Value = append(out.Value, render(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// provisioningStateFilter extracts X from a "provisioningState eq 'X'" filter.
func provisioningStateFilter(filter string) string {
	f := strings.TrimSpace(filter)

	const prefix = "provisioningstate eq "
	if len(f) <= len(prefix) || !strings.EqualFold(f[:len(prefix)], prefix) {
		return ""
	}

	return strings.Trim(strings.TrimSpace(f[len(prefix):]), "'")
}
