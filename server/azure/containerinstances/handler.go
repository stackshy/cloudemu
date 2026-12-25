// Package containerinstances implements the Azure Container Instances
// (Microsoft.ContainerInstance/containerGroups) ARM REST API as a
// server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerinstance/armcontainerinstance
// clients configured with a custom endpoint drive the shared ACI driver's
// container-group control plane here the same way they hit
// management.azure.com.
//
// Coverage:
//
//	PUT    .../providers/Microsoft.ContainerInstance/containerGroups/{name}   : ContainerGroups.BeginCreateOrUpdate (LRO, completes inline)
//	GET    .../providers/Microsoft.ContainerInstance/containerGroups/{name}   : ContainerGroups.Get
//	DELETE .../providers/Microsoft.ContainerInstance/containerGroups/{name}   : ContainerGroups.BeginDelete (LRO, completes inline)
//	GET    .../providers/Microsoft.ContainerInstance/containerGroups          : ContainerGroups.ListByResourceGroup / List
//	GET    .../containerGroups/{cg}/containers/{c}/logs                        : Containers.ListLogs
package containerinstances

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
)

const (
	providerName        = "Microsoft.ContainerInstance"
	typeContainerGroups = "containerGroups"

	// subResourceContainers identifies the per-container sub-path
	// .../containerGroups/{cg}/containers/{c}/{action}; subActionLogs and
	// subActionExec are the actions served on it.
	subResourceContainers = "containers"
	subActionLogs         = "logs"
	subActionExec         = "exec"

	// Container-group lifecycle POST verbs .../containerGroups/{cg}/{verb}.
	subActionStart   = "start"
	subActionStop    = "stop"
	subActionRestart = "restart"
)

// Handler serves Microsoft.ContainerInstance/containerGroups ARM requests
// against a ContainerInstances driver.
type Handler struct {
	aci driver.ContainerInstances
}

// New returns an Azure Container Instances handler backed by aci.
func New(aci driver.ContainerInstances) *Handler {
	return &Handler{aci: aci}
}

// rgPurger is the optional capability the Azure containerinstances.Mock
// exposes for the resource-group delete cascade. The shared driver interface
// has no such method, so the handler reaches it by type assertion.
type rgPurger interface {
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// PurgeResourceGroup deletes every container group in the resource group,
// backing the resource-group cascade delete. A driver without the capability
// is reported as an error rather than silently skipped.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	p, ok := h.aci.(rgPurger)
	if !ok {
		return cerrors.Newf(cerrors.Unimplemented, "container instances driver %T cannot purge a resource group", h.aci)
	}

	return p.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts ARM URLs targeting Microsoft.ContainerInstance/containerGroups.
// The provider name is unique among Azure handlers, so registration order is
// unconstrained; registered before the BlobStorage fallback.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == providerName && rp.ResourceType == typeContainerGroups
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, typeContainerGroups)
}

// ServeHTTP routes on the parsed path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")

		return
	}

	// Per-container sub-paths: .../containers/{c}/logs and .../containers/{c}/exec.
	if rp.SubResource == subResourceContainers {
		h.serveContainerAction(w, r, &rp)

		return
	}

	// Group lifecycle verbs: .../containerGroups/{cg}/{start|stop|restart}.
	if rp.ResourceName != "" && rp.SubResource != "" {
		h.serveGroupAction(w, r, &rp)

		return
	}

	// Collection list: no group name (subscription- or RG-scoped list).
	if rp.ResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		h.listGroups(w, r, &rp)

		return
	}

	h.serveNamedGroup(w, r, &rp)
}

// serveNamedGroup dispatches the method verbs on a single named container group.
func (h *Handler) serveNamedGroup(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateGroup(w, r, rp)
	case http.MethodPatch:
		h.updateGroup(w, r, rp)
	case http.MethodGet:
		h.getGroup(w, r, rp)
	case http.MethodDelete:
		h.deleteGroup(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveContainerAction routes the per-container sub-paths (logs, exec).
func (h *Handler) serveContainerAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch rp.SubResourceAction {
	case subActionLogs:
		h.containerLogs(w, r, rp)
	case subActionExec:
		h.execContainer(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveGroupAction routes the container-group lifecycle POST verbs.
func (h *Handler) serveGroupAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)

		return
	}

	switch rp.SubResource {
	case subActionStart, subActionStop, subActionRestart:
		h.lifecycleGroup(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}
