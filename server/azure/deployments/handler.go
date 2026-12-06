// Package deployments serves the Azure Resource Manager deployments API
// (Microsoft.Resources/deployments) at resource-group scope, the surface behind
// az deployment group, Bicep, azurerm_resource_group_template_deployment and
// armresources.DeploymentsClient.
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
// provisioningState. Only Incremental mode is supported.
package deployments

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/providers/azure/armdeployments"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	providerNamespace = "Microsoft.Resources"
	providersSegment  = "providers"
	deploymentType    = providerNamespace + "/deployments"

	codeNotImplemented   = "NotImplemented"
	codeInvalidContent   = "InvalidRequestContent"
	codeDeploymentFailed = "DeploymentFailed"

	pageSize = 100
)

// Handler serves resource-group deployments.
type Handler struct {
	store  *armdeployments.Mock
	tenant string
	router http.Handler
	now    func() time.Time

	mu         sync.Mutex
	whatIf     map[string]whatIfResult
	whatIfKeys []string
}

// New returns a deployments handler over store. A nil store gives the handler a
// private one. tenantID is what subscription().tenantId evaluates to.
func New(store *armdeployments.Mock, tenantID string) *Handler {
	if store == nil {
		store = armdeployments.New()
	}

	return &Handler{store: store, tenant: tenantID, now: time.Now, whatIf: map[string]whatIfResult{}}
}

// SetRouter installs the ARM router that deployed resources are created
// through. Until it is set, a deployment of any resource fails.
func (h *Handler) SetRouter(router http.Handler) { h.router = router }

// PurgeResourceGroup removes a resource group's deployment history, so deleting
// the group does not leave its deployments readable.
func (h *Handler) PurgeResourceGroup(_ context.Context, subscription, resourceGroup string) error {
	h.store.DeleteGroup(subscription, resourceGroup)
	return nil
}

// route is a parsed deployments request path.
type route struct {
	sub, rg, name, action, id string
	// segments is the number of path segments in the normalized form, which
	// tells a collection, a deployment, an action and an action-with-id apart.
	segments int
}

// Normalized path positions: /subscriptions/{sub}/resourcegroups/{rg}/providers/
// Microsoft.Resources/deployments[/{name}[/{action}[/{id}]]].
const (
	segCollection = 7
	segItem       = 8
	segAction     = 9
	segActionID   = 10
)

// parseRoute recognizes a resource-group deployments path. The operations API
// addresses a deployment without the provider segment
// (.../resourcegroups/{rg}/deployments/{name}/operations); that form is
// normalized to the provider form first.
func parseRoute(urlPath string) (*route, bool) {
	p := strings.Split(strings.Trim(urlPath, "/"), "/")

	const withoutProvider = 5
	if len(p) >= withoutProvider && strings.EqualFold(p[4], "deployments") {
		p = append(p[:4:4], append([]string{providersSegment, providerNamespace}, p[4:]...)...)
	}

	if len(p) < segCollection || len(p) > segActionID || !isDeploymentsPrefix(p) {
		return nil, false
	}

	rt := &route{sub: p[1], rg: p[3], segments: len(p)}

	segs := [...]*string{&rt.name, &rt.action, &rt.id}
	for i, s := range p[segCollection:] {
		*segs[i] = s
	}

	return rt, true
}

func isDeploymentsPrefix(p []string) bool {
	want := [...]string{"subscriptions", "", "resourcegroups", "", providersSegment, providerNamespace, "deployments"}

	for i, w := range want {
		if w != "" && !strings.EqualFold(p[i], w) {
			return false
		}
	}

	return true
}

// Matches claims resource-group deployments requests.
func (*Handler) Matches(r *http.Request) bool {
	_, ok := parseRoute(r.URL.Path)
	return ok
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "unknown deployments path")
		return
	}

	switch rt.segments {
	case segCollection:
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}

		h.list(w, r, rt)
	case segItem:
		h.serveItem(w, r, rt)
	default:
		h.serveAction(w, r, rt)
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}

func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodPut:
		h.put(w, r, rt)
	case http.MethodGet:
		h.get(w, r, rt)
	case http.MethodHead:
		h.head(w, rt)
	case http.MethodDelete:
		h.remove(w, r, rt)
	default:
		methodNotAllowed(w)
	}
}

// action is one sub-operation of a deployment: the HTTP method and path depth
// it answers (0 for any depth), and its handler.
type action struct {
	method   string
	segments int
	serve    func(h *Handler, w http.ResponseWriter, r *http.Request, rt *route)
}

// actions maps a lower-case action segment to its handler.
//
//nolint:gochecknoglobals // read-only routing table
var actions = map[string]action{
	"validate":               {http.MethodPost, segAction, (*Handler).validate},
	"whatif":                 {http.MethodPost, segAction, (*Handler).startWhatIf},
	"exporttemplate":         {http.MethodPost, segAction, (*Handler).exportTemplate},
	"cancel":                 {http.MethodPost, segAction, (*Handler).cancel},
	"operations":             {http.MethodGet, 0, (*Handler).operations},
	"operationstatuses":      {http.MethodGet, segActionID, (*Handler).operationStatus},
	"whatifoperationresults": {http.MethodGet, segActionID, (*Handler).whatIfPoll},
}

func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rt *route) {
	a, ok := actions[strings.ToLower(rt.action)]
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "InvalidResourceType",
			"The resource type 'deployments/"+rt.action+"' could not be found for api version of the deployments API.")

		return
	}

	if r.Method != a.method || (a.segments != 0 && rt.segments != a.segments) {
		methodNotAllowed(w)
		return
	}

	a.serve(h, w, r, rt)
}

func (h *Handler) get(w http.ResponseWriter, _ *http.Request, rt *route) {
	d, ok := h.store.Get(rt.sub, rt.rg, rt.name)
	if !ok {
		notFound(w, rt)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, render(&d))
}

func (h *Handler) head(w http.ResponseWriter, rt *route) {
	if _, ok := h.store.Get(rt.sub, rt.rg, rt.name); !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func notFound(w http.ResponseWriter, rt *route) {
	azurearm.WriteError(w, http.StatusNotFound, "DeploymentNotFound",
		"Deployment '"+rt.name+"' could not be found.")
}

// remove deletes a deployment record (never the resources it created). It
// answers 202 with a Location the SDK polls, and 204 when there is nothing to
// delete.
func (h *Handler) remove(w http.ResponseWriter, r *http.Request, rt *route) {
	if !h.store.Delete(rt.sub, rt.rg, rt.name) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Location", statusURL(r, rt, "del-"+rt.name))
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, rt *route) {
	all := h.store.List(rt.sub, rt.rg)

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
