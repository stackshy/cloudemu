package frontdoor

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	fddriver "github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
)

// serveRoute routes .../afdEndpoints/{ep}/routes[/{r}] (Routes.*). The handlers
// decode the body and map errors; the origin group, validation, defaults and the
// conflict rule live in the provider.
func (h *Handler) serveRoute(w http.ResponseWriter, r *http.Request, np *nestedPath) {
	dispatchNested(w, r, np, &nestedOps{
		put: h.createOrUpdateRoute, get: h.getRoute, patch: h.updateRoute,
		del: h.deleteRoute, list: h.listRoutes,
	})
}

// createOrUpdateRoute handles PUT (Routes.BeginCreate): a full replace.
func (h *Handler) createOrUpdateRoute(w http.ResponseWriter, r *http.Request, np *nestedPath) {
	route, ok := decodeRoute(w, r)
	if !ok {
		return
	}

	stored, created, err := h.fd.CreateOrUpdateRoute(r.Context(), np.rg, np.profile, np.parent, np.name, route)
	if err != nil {
		writePutErr(w, err)
		return
	}

	writeCreated(w, created, toRouteJSON(np.sub, stored))
}

// updateRoute handles PATCH (Routes.BeginUpdate): the provider overlays the
// supplied property keys on the stored ones and re-validates the merge (so
// repointing originGroup at a missing group, or into a conflict, is refused).
func (h *Handler) updateRoute(w http.ResponseWriter, r *http.Request, np *nestedPath) {
	patch, ok := decodeRoute(w, r)
	if !ok {
		return
	}

	stored, err := h.fd.UpdateRoute(r.Context(), np.rg, np.profile, np.parent, np.name, patch)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toRouteJSON(np.sub, stored))
}

// decodeRoute reads a route body. It writes the error response and returns false
// on failure.
func decodeRoute(w http.ResponseWriter, r *http.Request) (fddriver.AzureFrontDoorRoute, bool) {
	var body nestedJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return fddriver.AzureFrontDoorRoute{}, false
	}

	return fddriver.AzureFrontDoorRoute{Properties: body.Properties}, true
}

func (h *Handler) getRoute(w http.ResponseWriter, r *http.Request, np *nestedPath) {
	stored, err := h.fd.GetRoute(r.Context(), np.rg, np.profile, np.parent, np.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toRouteJSON(np.sub, stored))
}

func (h *Handler) deleteRoute(w http.ResponseWriter, r *http.Request, np *nestedPath) {
	writeDeleteResult(w, h.fd.DeleteRoute(r.Context(), np.rg, np.profile, np.parent, np.name))
}

//nolint:dupl // parallel to listOrigins over distinct grandchild types and driver methods.
func (h *Handler) listRoutes(w http.ResponseWriter, r *http.Request, np *nestedPath) {
	stored, err := h.fd.ListRoutes(r.Context(), np.rg, np.profile, np.parent)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := nestedListResult{Value: make([]nestedJSON, 0, len(stored))}
	for i := range stored {
		out.Value = append(out.Value, toRouteJSON(np.sub, &stored[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// toRouteJSON reconstructs the ARM route body from the stored route (so the id,
// name and endpointName carry the stored casing), stamping the computed
// read-only properties.
func toRouteJSON(sub string, rt *fddriver.AzureFrontDoorRoute) nestedJSON {
	id := grandchildID(sub, rt.ResourceGroup, rt.Profile, subTypeEndpoints, rt.Endpoint, subTypeRoutes, rt.Name)

	return nestedJSON{
		ID:   id,
		Name: rt.Name,
		Type: routeResourceType,
		Etag: storedETag(rt.ETag, id),
		Properties: withComputed(rt.Properties, map[string]any{
			originGroupKey: map[string]any{
				"id": azurearm.BuildResourceID(sub, rt.ResourceGroup, providerName, typeProfiles, rt.Profile) +
					"/" + subTypeOrigGroups + "/" + rt.OriginGroup,
			},
			endpointNameKey:      rt.Endpoint,
			provisioningStateKey: provisioningStateSucceeded,
			deploymentStatusKey:  deploymentStatusNotStarted,
		}),
	}
}
