// Package appinsights serves the Azure Application Insights ARM control-plane API
// (Microsoft.Insights/components). Real azure-sdk-for-go armapplicationinsights
// and the Terraform azurerm provider drive this surface the same way they hit
// management.azure.com.
//
// The driver owns the rules: the defaults, the keys Azure computes once at
// create, the billing features and the API keys. ConnectionString is derived here
// from the stored key, region and app id, and kind is a top-level field the
// generic property-echo overlay cannot reach, so it is modeled explicitly.
//
// The handler shares the microsoft.insights provider with the Azure
// Monitor handler but claims the disjoint "components" resource type, so their
// registration order is unconstrained.
package appinsights

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
)

// Handler serves Microsoft.Insights/components requests over the Application
// Insights driver.
type Handler struct {
	components driver.Components
}

// New returns an Application Insights control-plane handler over d.
func New(d driver.Components) *Handler {
	return &Handler{components: d}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims reports whether r targets a Microsoft.Insights/components URL. The
// provider is matched case-insensitively because armapplicationinsights emits
// "Microsoft.Insights" while other tooling emits the lowercase form.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)

	return ok && strings.EqualFold(rp.Provider, providerName) && strings.EqualFold(rp.ResourceType, typeComponent)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, typeComponent)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	if rp.ResourceName == "" {
		h.list(w, r, &rp)
		return
	}

	if strings.EqualFold(rp.SubResource, subBillingFeatures) && rp.SubResourceName == "" {
		h.serveBillingFeatures(w, r, &rp)
		return
	}

	if strings.EqualFold(rp.SubResource, subAPIKeys) && rp.Depth <= apiKeyMaxDepth {
		h.serveAPIKeys(w, r, &rp)
		return
	}

	if azurearm.GuardLeaf(w, r, &rp, "ProactiveDetectionConfigs", "exportconfiguration", "analyticsItems") {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, &rp)
	case http.MethodPatch:
		h.patch(w, r, &rp)
	case http.MethodGet:
		h.get(w, r, &rp)
	case http.MethodDelete:
		h.delete(w, r, &rp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func refOf(rp *azurearm.ResourcePath) driver.ComponentRef {
	return driver.ComponentRef{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Name: rp.ResourceName}
}

// createOrUpdate handles PUT.
func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "missing resourceGroups segment")
		return
	}

	var req componentRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	c, err := h.components.CreateOrUpdateComponent(r.Context(), refOf(rp), req.input())
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// Real ARM answers 200 for both create and replace of a component, and
	// azurerm treats any other status on this PUT as a failure.
	azurearm.WriteJSON(w, http.StatusOK, toResponse(c))
}

// patch handles the ARM Update (HTTP PATCH). Update on a missing component is a
// 404.
func (h *Handler) patch(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req componentRequest
	if !azurearm.DecodeJSONFor(w, r, &req, func() bool { return h.exists(w, r, rp, writeComponentErr) }) {
		return
	}

	c, err := h.components.UpdateComponent(r.Context(), refOf(rp), req.input())
	if err != nil {
		writeComponentErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResponse(c))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	c, err := h.components.GetComponent(r.Context(), refOf(rp))
	if err != nil {
		writeComponentErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResponse(c))
}

// exists reports whether the component rp names is there, and writes the answer
// with writeErr when it is not.
func (h *Handler) exists(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
	writeErr func(http.ResponseWriter, *azurearm.ResourcePath, error),
) bool {
	if _, err := h.components.GetComponent(r.Context(), refOf(rp)); err != nil {
		writeErr(w, rp, err)
		return false
	}

	return true
}

// writeComponentErr writes the error of an operation on the component rp names.
func writeComponentErr(w http.ResponseWriter, rp *azurearm.ResourcePath, err error) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "component "+rp.ResourceName+" not found")
		return
	}

	azurearm.WriteCErr(w, err)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	components, err := h.components.ListComponents(r.Context(), rp.Subscription, rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := componentListResponse{Value: make([]componentResponse, 0, len(components))}
	for i := range components {
		out.Value = append(out.Value, toResponse(&components[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// delete removes a component. ARM DELETE is idempotent: a missing component
// returns 204 No Content, an existing one 200 OK.
func (h *Handler) delete(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.components.DeleteComponent(r.Context(), refOf(rp))

	switch {
	case err != nil:
		azurearm.WriteCErr(w, err)
	case existed:
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// PurgeResourceGroup deletes every component under sub/rg, so a resource-group
// delete cascades into them (resourcegroups.ResourceGroupPurger).
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return h.components.PurgeResourceGroup(ctx, subscription, resourceGroup)
}
