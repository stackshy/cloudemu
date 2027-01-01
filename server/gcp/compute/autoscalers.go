package compute

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

type autoscalerListResponse struct {
	Kind          string     `json:"kind"`
	ID            string     `json:"id"`
	Items         []struct{} `json:"items"`
	NextPageToken string     `json:"nextPageToken,omitempty"`
	SelfLink      string     `json:"selfLink"`
}

// serveAutoscalersRoute answers autoscalers.list and regionAutoscalers.list,
// which gcloud calls to show whether a managed instance group is autoscaled.
// Autoscalers cannot be created here, so the list is always empty.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveAutoscalersRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet || rp.ResourceName != "" {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	kind := "compute#autoscalerList"

	switch rp.Scope {
	case gcprest.ScopeZones:
		if !h.checkZone(w, r, rp.ScopeName) {
			return
		}
	case gcprest.ScopeRegions:
		if !h.checkRegion(w, r, rp.ScopeName) {
			return
		}

		kind = "compute#regionAutoscalerList"
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	items, next, ok := gcplist.FilterPage(w, r, []struct{}{}, func(struct{}) string { return "" })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, autoscalerListResponse{
		Kind:          kind,
		ID:            "projects/" + rp.Project + "/" + rp.Scope + "/" + rp.ScopeName + "/" + resourceAutoscalers,
		Items:         items,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName, resourceAutoscalers, ""),
	})
}

// checkZone writes the driver's error when zone is not a zone.
func (h *Handler) checkZone(w http.ResponseWriter, r *http.Request, zone string) bool {
	if _, err := h.gce.GetZoneGCP(r.Context(), zone); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	return true
}

// checkRegion writes the driver's error when region is not a region.
func (h *Handler) checkRegion(w http.ResponseWriter, r *http.Request, region string) bool {
	if _, err := h.gce.GetRegionGCP(r.Context(), region); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	return true
}
