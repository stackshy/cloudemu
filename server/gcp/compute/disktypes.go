package compute

import (
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

type diskTypeResponse struct {
	Kind              string `json:"kind"`
	ID                string `json:"id"`
	CreationTimestamp string `json:"creationTimestamp"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	ValidDiskSize     string `json:"validDiskSize"`
	Zone              string `json:"zone,omitempty"`
	Region            string `json:"region,omitempty"`
	SelfLink          string `json:"selfLink"`
	DefaultDiskSizeGb string `json:"defaultDiskSizeGb"`
}

type diskTypeListResponse struct {
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Items         []diskTypeResponse `json:"items"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
	SelfLink      string             `json:"selfLink"`
}

type diskTypesScopedList struct {
	DiskTypes []diskTypeResponse `json:"diskTypes"`
}

type diskTypeAggregatedListResponse struct {
	Kind          string                         `json:"kind"`
	ID            string                         `json:"id"`
	Items         map[string]diskTypesScopedList `json:"items"`
	NextPageToken string                         `json:"nextPageToken,omitempty"`
	SelfLink      string                         `json:"selfLink"`
}

// serveDiskTypesRoute answers diskTypes.get and diskTypes.list for zones and
// regions. diskTypes is read-only: every other method is 501.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveDiskTypesRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet || rp.Action != "" {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	catalog, err := h.gce.ListDiskTypesGCP(r.Context(), rp.Scope, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)

	if rp.ResourceName == "" {
		listDiskTypes(w, r, rp, catalog, host)
		return
	}

	for i := range catalog {
		if catalog[i].Name == rp.ResourceName {
			gcprest.WriteJSON(w, http.StatusOK, toDiskTypeResponse(&catalog[i], rp.Project, rp.Scope, rp.ScopeName, host))
			return
		}
	}

	gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound,
		"The resource 'projects/"+rp.Project+"/"+rp.Scope+"/"+rp.ScopeName+"/diskTypes/"+rp.ResourceName+"' was not found"))
}

//nolint:gocritic // rp is a request-scoped value
func listDiskTypes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, catalog []computedriver.GCPDiskType, host string) {
	items := make([]diskTypeResponse, 0, len(catalog))

	for i := range catalog {
		items = append(items, toDiskTypeResponse(&catalog[i], rp.Project, rp.Scope, rp.ScopeName, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(d diskTypeResponse) string { return d.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, diskTypeListResponse{
		Kind:          "compute#diskTypeList",
		ID:            "projects/" + rp.Project + "/" + rp.Scope + "/" + rp.ScopeName + "/diskTypes",
		Items:         page,
		NextPageToken: next,
		SelfLink:      strings.TrimSuffix(gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, "diskTypes", ""), "/"),
	})
}

// aggregatedListDiskTypes handles GET /aggregated/diskTypes, grouping the
// zonal catalog under every zone and the regional one under every region.
//
//nolint:gocritic // rp is a request-scoped value
func aggregatedListDiskTypes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	host := hostFromRequest(r)
	zonal, regional := computedriver.GCPZonalDiskTypes(), computedriver.GCPRegionalDiskTypes()
	zones := len(computedriver.GCPRegions()) * avgZonesPerRegion
	all := make([]gcplist.Scoped[diskTypeResponse], 0, zones*len(zonal))

	for _, region := range computedriver.GCPRegions() {
		for _, zone := range region.ZoneNames() {
			for i := range zonal {
				all = append(all, gcplist.Scoped[diskTypeResponse]{
					Scope: gcprest.ScopeZones + "/" + zone,
					Item:  toDiskTypeResponse(&zonal[i], rp.Project, gcprest.ScopeZones, zone, host),
				})
			}
		}

		for i := range regional {
			all = append(all, gcplist.Scoped[diskTypeResponse]{
				Scope: gcprest.ScopeRegions + "/" + region.Name,
				Item:  toDiskTypeResponse(&regional[i], rp.Project, gcprest.ScopeRegions, region.Name, host),
			})
		}
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, func(d diskTypeResponse) string { return d.Name })
	if !ok {
		return
	}

	items := make(map[string]diskTypesScopedList, len(grouped))
	for key, list := range grouped {
		items[key] = diskTypesScopedList{DiskTypes: list}
	}

	gcprest.WriteJSON(w, http.StatusOK, diskTypeAggregatedListResponse{
		Kind:          "compute#diskTypeAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/diskTypes",
		Items:         items,
		NextPageToken: next,
		SelfLink:      strings.TrimSuffix(host, "/") + "/compute/v1/projects/" + rp.Project + "/aggregated/diskTypes",
	})
}

func toDiskTypeResponse(spec *computedriver.GCPDiskType, project, scope, scopeName, host string) diskTypeResponse {
	resp := diskTypeResponse{
		Kind:              "compute#diskType",
		ID:                numericID(scope + "/" + scopeName + "/diskType/" + spec.Name),
		CreationTimestamp: scopeCreationTimestamp,
		Name:              spec.Name,
		Description:       spec.Description,
		ValidDiskSize:     spec.ValidSize,
		SelfLink:          gcprest.SelfLink(host, project, scope, scopeName, "diskTypes", spec.Name),
		DefaultDiskSizeGb: strconv.Itoa(spec.DefaultSizeGb),
	}

	link := strings.TrimSuffix(host, "/") + "/compute/v1/projects/" + project + "/" + scope + "/" + scopeName
	if scope == gcprest.ScopeRegions {
		resp.Region = link
	} else {
		resp.Zone = link
	}

	return resp
}
