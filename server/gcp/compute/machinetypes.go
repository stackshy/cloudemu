package compute

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

type machineTypeResponse struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	GuestCpus   int64  `json:"guestCpus"`
	MemoryMb    int64  `json:"memoryMb,omitempty"`
	Zone        string `json:"zone"`
	SelfLink    string `json:"selfLink"`
}

type machineTypeListResponse struct {
	Kind          string                `json:"kind"`
	ID            string                `json:"id"`
	Items         []machineTypeResponse `json:"items"`
	NextPageToken string                `json:"nextPageToken,omitempty"`
	SelfLink      string                `json:"selfLink"`
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveMachineTypesRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	if rp.Scope != gcprest.ScopeZones {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "machineTypes are zonal resources")
		return
	}

	if !h.checkZone(w, rp.Project, rp.ScopeName) {
		return
	}

	catalog, ok := h.compute.(computedriver.GCPMachineTypeCatalog)
	if !ok {
		writeNotImplemented(w, "machineTypes")
		return
	}

	if rp.ResourceName == "" {
		listMachineTypes(w, r, rp, catalog)
		return
	}

	getMachineType(w, r, rp, catalog)
}

//nolint:gocritic // rp is a request-scoped value
func getMachineType(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, catalog computedriver.GCPMachineTypeCatalog) {
	mt, ok := catalog.LookupMachineTypeGCP(rp.ResourceName)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown machine type: "+rp.ResourceName)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toMachineTypeResponse(&mt, rp, hostFromRequest(r)))
}

//nolint:gocritic // rp is a request-scoped value
func listMachineTypes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, catalog computedriver.GCPMachineTypeCatalog) {
	host := hostFromRequest(r)
	all := catalog.PredefinedMachineTypesGCP()
	items := make([]machineTypeResponse, 0, len(all))

	for i := range all {
		items = append(items, toMachineTypeResponse(&all[i], rp, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(m machineTypeResponse) string { return m.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, machineTypeListResponse{
		Kind:          "compute#machineTypeList",
		ID:            "projects/" + rp.Project + "/zones/" + rp.ScopeName + "/machineTypes",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, rp.ScopeName, "machineTypes", ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func toMachineTypeResponse(mt *computedriver.GCPMachineType, rp gcprest.ResourcePath, host string) machineTypeResponse {
	return machineTypeResponse{
		Kind:        "compute#machineType",
		ID:          numericID(rp.ScopeName + "/" + mt.Name),
		Name:        mt.Name,
		Description: mt.Description,
		GuestCpus:   mt.GuestCPUs,
		MemoryMb:    mt.MemoryMb,
		Zone:        host + "/compute/v1/projects/" + rp.Project + "/zones/" + rp.ScopeName,
		SelfLink:    gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, rp.ScopeName, "machineTypes", mt.Name),
	}
}
