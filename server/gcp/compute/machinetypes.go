package compute

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "machineTypes are zonal resources"))
		return
	}

	if rp.ResourceName == "" {
		h.listMachineTypes(w, r, rp)
		return
	}

	h.getMachineType(w, r, rp)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getMachineType(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	spec, err := h.machineType(r.Context(), rp.ScopeName, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toMachineTypeResponse(spec, rp, hostFromRequest(r)))
}

func (h *Handler) machineType(ctx context.Context, zone, name string) (*computedriver.GCPMachineType, error) {
	if catalog, ok := h.gce.(computedriver.GCPZonalMachineTypes); ok {
		return catalog.GetZonalMachineTypeGCP(ctx, zone, name)
	}

	// Drivers without zonal lookup expose the zone and type separately.
	if _, err := h.gce.GetZoneGCP(ctx, zone); err != nil {
		return nil, err
	}

	return h.gce.GetMachineTypeGCP(ctx, name)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listMachineTypes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	catalog, err := h.gce.ListMachineTypesGCP(r.Context(), rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	items := make([]machineTypeResponse, 0, len(catalog))

	for i := range catalog {
		items = append(items, toMachineTypeResponse(&catalog[i], rp, host))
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
func toMachineTypeResponse(spec *computedriver.GCPMachineType, rp gcprest.ResourcePath, host string) machineTypeResponse {
	return machineTypeResponse{
		Kind:        "compute#machineType",
		ID:          numericID(rp.ScopeName + "/" + spec.Name),
		Name:        spec.Name,
		Description: spec.Description,
		GuestCpus:   spec.GuestCPUs,
		MemoryMb:    spec.MemoryMb,
		Zone:        host + "/compute/v1/projects/" + rp.Project + "/zones/" + rp.ScopeName,
		SelfLink:    gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, rp.ScopeName, "machineTypes", spec.Name),
	}
}
