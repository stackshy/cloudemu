package compute

import (
	"net/http"
	"strconv"
	"strings"

	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// diskTypeSpec is one entry in the disk type catalog. Like machineTypes,
// diskTypes is a read-only reference catalog; disk selfLinks
// (".../diskTypes/pd-ssd") resolve against it.
type diskTypeSpec struct {
	name        string
	description string
	validSize   string
	defaultGb   string
}

const (
	diskTypePDSSD      = "pd-ssd"
	diskTypePDStandard = "pd-standard"
	diskTypePDBalanced = "pd-balanced"
	diskSizeStandard   = "10GB-65536GB"
)

// zonalDiskTypes is the provider's zonal catalog in wire form.
func zonalDiskTypes() []diskTypeSpec {
	types := gcecompute.ZonalDiskTypes()
	out := make([]diskTypeSpec, 0, len(types))

	for _, t := range types {
		out = append(out, diskTypeSpec{t.Name, t.Description, t.ValidSize(), strconv.Itoa(t.DefaultSizeGb)})
	}

	return out
}

// regionalDiskTypes is the catalog GCP reports for a region.
var regionalDiskTypes = []diskTypeSpec{ //nolint:gochecknoglobals // static lookup table
	{diskTypePDBalanced, "Balanced Regional Persistent Disk", diskSizeStandard, "100"},
	{diskTypePDSSD, "SSD Regional Persistent Disk", diskSizeStandard, "100"},
	{diskTypePDStandard, "Standard Regional Persistent Disk", "200GB-65536GB", "500"},
}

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

	if !h.checkDiskTypeScope(w, &rp) {
		return
	}

	catalog := diskTypeCatalogFor(rp.Scope)
	host := hostFromRequest(r)

	if rp.ResourceName == "" {
		listDiskTypes(w, r, rp, catalog, host)
		return
	}

	for i := range catalog {
		if catalog[i].name == rp.ResourceName {
			gcprest.WriteJSON(w, http.StatusOK, toDiskTypeResponse(&catalog[i], rp.Project, rp.Scope, rp.ScopeName, host))
			return
		}
	}

	gcprest.WriteError(w, http.StatusNotFound, "notFound",
		"The resource 'projects/"+rp.Project+"/"+rp.Scope+"/"+rp.ScopeName+"/diskTypes/"+rp.ResourceName+"' was not found")
}

// checkDiskTypeScope writes the 404 when rp does not address a zone or region
// that exists.
func (h *Handler) checkDiskTypeScope(w http.ResponseWriter, rp *gcprest.ResourcePath) bool {
	switch rp.Scope {
	case gcprest.ScopeZones:
		return h.checkZone(w, rp.Project, rp.ScopeName)
	case gcprest.ScopeRegions:
		return h.checkRegion(w, rp.Project, rp.ScopeName)
	}

	gcprest.WriteError(w, http.StatusNotFound, "notFound",
		"The resource 'projects/"+rp.Project+"/"+rp.Scope+"/"+rp.ScopeName+"' was not found")

	return false
}

func diskTypeCatalogFor(scope string) []diskTypeSpec {
	if scope == gcprest.ScopeRegions {
		return regionalDiskTypes
	}

	return zonalDiskTypes()
}

//nolint:gocritic // rp is a request-scoped value
func listDiskTypes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, catalog []diskTypeSpec, host string) {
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
func (h *Handler) aggregatedListDiskTypes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	catalog, ok := h.locations()
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	host := hostFromRequest(r)
	regions := catalog.RegionsGCP()
	all := make([]gcplist.Scoped[diskTypeResponse], 0, len(regions)*avgZonesPerRegion*len(gcecompute.ZonalDiskTypes()))

	for _, region := range regions {
		for _, zone := range region.Zones {
			zonal := zonalDiskTypes()

			for i := range zonal {
				all = append(all, gcplist.Scoped[diskTypeResponse]{
					Scope: gcprest.ScopeZones + "/" + zone,
					Item:  toDiskTypeResponse(&zonal[i], rp.Project, gcprest.ScopeZones, zone, host),
				})
			}
		}

		for i := range regionalDiskTypes {
			all = append(all, gcplist.Scoped[diskTypeResponse]{
				Scope: gcprest.ScopeRegions + "/" + region.Name,
				Item:  toDiskTypeResponse(&regionalDiskTypes[i], rp.Project, gcprest.ScopeRegions, region.Name, host),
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

func toDiskTypeResponse(spec *diskTypeSpec, project, scope, scopeName, host string) diskTypeResponse {
	resp := diskTypeResponse{
		Kind:              "compute#diskType",
		ID:                numericID(scope + "/" + scopeName + "/diskType/" + spec.name),
		CreationTimestamp: scopeCreationTimestamp,
		Name:              spec.name,
		Description:       spec.description,
		ValidDiskSize:     spec.validSize,
		SelfLink:          gcprest.SelfLink(host, project, scope, scopeName, "diskTypes", spec.name),
		DefaultDiskSizeGb: spec.defaultGb,
	}

	link := strings.TrimSuffix(host, "/") + "/compute/v1/projects/" + project + "/" + scope + "/" + scopeName
	if scope == gcprest.ScopeRegions {
		resp.Region = link
	} else {
		resp.Zone = link
	}

	return resp
}
