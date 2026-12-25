// Package loganalytics implements the Azure Log Analytics
// (Microsoft.OperationalInsights/workspaces) ARM REST API as a server.Handler.
// Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/operationalinsights/armoperationalinsights
// clients configured with a custom endpoint hit this handler the same way they
// hit management.azure.com, driving the shared logging driver.
//
// The workspace lifecycle (CreateOrUpdate / Get / List / Delete) maps onto the
// logging driver's log-group lifecycle: a workspace is a log group. The
// retention-in-days and tags carry across the driver; the Azure-only ARM fields
// (provisioningState, customerId, sku, location) live in the wire handler's
// per-workspace metadata. Workspace child resources (savedSearches, tables,
// dataExports) have no portable equivalent; they and the metadata live in the
// Log Analytics provider's persisted ARM state.
//
// Microsoft.OperationalInsights is a distinct ARM provider name from every
// other Azure handler (compute, network, DNS, sql, …), so registration order is
// unconstrained. It must register before the permissive BlobStorage fallback.
//
// Coverage:
//
//	PUT    .../workspaces/{w}                                : Workspaces.BeginCreateOrUpdate (LRO, completes inline)
//	GET    .../workspaces/{w}                                : Workspaces.Get
//	DELETE .../workspaces/{w}                                : Workspaces.BeginDelete (LRO, completes inline)
//	GET    .../providers/Microsoft.OperationalInsights/workspaces : Workspaces.NewListPager (subscription scope)
//	GET    .../resourceGroups/{rg}/…/workspaces             : Workspaces.NewListByResourceGroupPager
//	PUT/GET/DELETE .../workspaces/{w}/savedSearches/{id}     : SavedSearchesClient
//	GET    .../workspaces/{w}/savedSearches                  : SavedSearchesClient.ListByWorkspace
//	PUT/GET/DELETE .../workspaces/{w}/tables/{name}          : TablesClient
//	PUT/GET/DELETE .../workspaces/{w}/dataExports/{name}     : DataExportsClient
//	POST   .../workspaces/{w}/sharedKeys                     : SharedKeysClient.GetSharedKeys
//	GET    .../[resourceGroups/{rg}/]…/deletedWorkspaces     : DeletedWorkspacesClient.List[ByResourceGroup]
package loganalytics

import (
	"net/http"
	"strings"

	laprov "github.com/stackshy/cloudemu/v2/providers/azure/loganalytics"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const (
	providerName = "Microsoft.OperationalInsights"
	// typeWorkspaces is the ARM resource type. The subscription-scoped list path
	// may serialize it lowercase, so matching is case-insensitive.
	typeWorkspaces = "workspaces"
	// typeDeletedWorkspaces lists soft-deleted workspaces.
	typeDeletedWorkspaces = "deletedWorkspaces"

	subSavedSearches = "savedSearches"
	subTables        = "tables"
	subDataExports   = "dataExports"
	subSharedKeys    = "sharedKeys"

	// childMaxDepth is the deepest child route: workspaces/{w}/{child}/{name}.
	childMaxDepth = 3
)

// Handler serves Microsoft.OperationalInsights/workspaces ARM requests against
// a logging driver.
type Handler struct {
	logs logdriver.Logging
	arm  *laprov.ARMState
}

// armStateHolder is the Azure Log Analytics provider's persisted ARM state
// (workspace metadata and child resources).
type armStateHolder interface {
	ARM() *laprov.ARMState
}

// New returns an Azure Log Analytics handler backed by l. When l is the Azure
// Log Analytics provider, the workspace metadata and children persist with it;
// any other logging driver gets private, unpersisted state.
func New(l logdriver.Logging) *Handler {
	h := &Handler{logs: l}

	if holder, ok := l.(armStateHolder); ok && holder.ARM() != nil {
		h.arm = holder.ARM()
	} else {
		h.arm = laprov.NewARMState()
	}

	return h
}

// isWorkspacesType reports whether the ARM resource type is workspaces,
// case-insensitively.
func isWorkspacesType(resourceType string) bool {
	return strings.EqualFold(resourceType, typeWorkspaces)
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts ARM URLs targeting Microsoft.OperationalInsights/workspaces.
// Its provider name is disjoint from every other Azure handler, so registration
// order is unconstrained. Registered before the BlobStorage fallback.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == providerName &&
		(isWorkspacesType(rp.ResourceType) || strings.EqualFold(rp.ResourceType, typeDeletedWorkspaces))
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, typeWorkspaces, typeDeletedWorkspaces)
}

// ServeHTTP routes on the parsed path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	if strings.EqualFold(rp.ResourceType, typeDeletedWorkspaces) {
		serveDeletedWorkspaces(w, r, &rp)
		return
	}

	// Collection list: no workspace name (subscription- or RG-scoped list).
	if rp.ResourceName == "" {
		h.serveWorkspaceCollection(w, r, &rp)
		return
	}

	// A child resource or action verb hangs off the workspace.
	if rp.SubResource != "" {
		h.serveSubResource(w, r, &rp)
		return
	}

	h.serveWorkspace(w, r, &rp)
}

func (h *Handler) serveWorkspaceCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	h.listWorkspaces(w, r, rp)
}

func (h *Handler) serveWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateWorkspace(w, r, rp)
	case http.MethodGet:
		h.getWorkspace(w, r, rp)
	case http.MethodDelete:
		h.deleteWorkspace(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveSubResource routes the workspace child resources and the sharedKeys
// action verb. An unknown sub-resource is a 404 rather than the old bug where
// every child was misrouted to createOrUpdateWorkspace and echoed the workspace.
func (h *Handler) serveSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	switch rp.SubResource {
	case subSharedKeys:
		h.getSharedKeys(w, r, rp)
	case subSavedSearches, subTables, subDataExports:
		h.serveChild(w, r, rp)
	default:
		azurearm.WriteUnknownType(w, r, rp)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}
