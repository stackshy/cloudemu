package compute

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// zoneResponse is compute#zone. Terraform's google_compute_instance calls
// zones.get before creating an instance, and google_compute_zones /
// `gcloud compute zones list` call zones.list.
type zoneResponse struct {
	Kind                  string   `json:"kind"`
	ID                    string   `json:"id"`
	CreationTimestamp     string   `json:"creationTimestamp"`
	Name                  string   `json:"name"`
	Description           string   `json:"description"`
	Status                string   `json:"status"`
	Region                string   `json:"region"`
	SelfLink              string   `json:"selfLink"`
	AvailableCPUPlatforms []string `json:"availableCpuPlatforms"`
	SupportsPzs           bool     `json:"supportsPzs"`
}

// regionResponse is compute#region.
type regionResponse struct {
	Kind              string        `json:"kind"`
	ID                string        `json:"id"`
	CreationTimestamp string        `json:"creationTimestamp"`
	Name              string        `json:"name"`
	Description       string        `json:"description"`
	Status            string        `json:"status"`
	SelfLink          string        `json:"selfLink"`
	Zones             []string      `json:"zones"`
	Quotas            []regionQuota `json:"quotas"`
	SupportsPzs       bool          `json:"supportsPzs"`
}

type regionQuota struct {
	Metric string  `json:"metric"`
	Limit  float64 `json:"limit"`
	Usage  float64 `json:"usage"`
}

type zoneListResponse struct {
	Kind          string         `json:"kind"`
	ID            string         `json:"id"`
	Items         []zoneResponse `json:"items"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
	SelfLink      string         `json:"selfLink"`
}

type regionListResponse struct {
	Kind          string           `json:"kind"`
	ID            string           `json:"id"`
	Items         []regionResponse `json:"items"`
	NextPageToken string           `json:"nextPageToken,omitempty"`
	SelfLink      string           `json:"selfLink"`
}

const (
	// statusUp is GCP's compute#zone / compute#region "operational" status.
	statusUp = "UP"

	// scopeCreationTimestamp is the creationTimestamp GCP reports for every
	// zone and region.
	scopeCreationTimestamp = "1969-12-31T16:00:00.000-08:00"

	// listPathSegments is len(["projects", "{p}", "zones"|"regions"]).
	listPathSegments = 3

	// avgZonesPerRegion sizes the zones.list slice.
	avgZonesPerRegion = 3
)

// isScopeList reports whether urlPath is the bare zones.list / regions.list
// collection (".../projects/{p}/zones" or ".../regions"), which ParsePath does
// not model because it has no scope name.
func isScopeList(urlPath string) (project, scope string, ok bool) {
	if !strings.HasPrefix(urlPath, gcprest.BasePrefix) {
		return "", "", false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, gcprest.BasePrefix), "/")
	if len(parts) != listPathSegments || parts[0] != segProjects {
		return "", "", false
	}

	if parts[2] != gcprest.ScopeZones && parts[2] != gcprest.ScopeRegions {
		return "", "", false
	}

	return parts[1], parts[2], true
}

// locations returns the compute capability that knows the regions and zones.
func (h *Handler) locations() (computedriver.GCPLocationCatalog, bool) {
	c, ok := computedriver.ComputeAs[computedriver.GCPLocationCatalog](h.compute)

	return c, ok
}

// checkZone writes the driver's error for a zone that does not exist.
func (h *Handler) checkZone(w http.ResponseWriter, project, zone string) bool {
	if c, ok := h.locations(); ok {
		return writeIfErr(w, c.CheckZoneGCP(project, zone))
	}

	return true
}

// checkRegion writes the driver's error for a region that does not exist.
func (h *Handler) checkRegion(w http.ResponseWriter, project, region string) bool {
	if c, ok := h.locations(); ok {
		_, err := c.GetRegionGCP(project, region)
		return writeIfErr(w, err)
	}

	return true
}

// writeIfErr writes err when it is set and reports whether the request may go on.
func writeIfErr(w http.ResponseWriter, err error) bool {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	return true
}

// serveScopeList answers zones.list and regions.list.
func (h *Handler) serveScopeList(w http.ResponseWriter, r *http.Request, project, scope string) {
	catalog, ok := h.locations()
	if r.Method != http.MethodGet || !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	if scope == gcprest.ScopeRegions {
		listRegions(w, r, project, catalog.RegionsGCP())
		return
	}

	listZones(w, r, project, catalog.RegionsGCP())
}

func listRegions(w http.ResponseWriter, r *http.Request, project string, regions []computedriver.GCPRegion) {
	host := hostFromRequest(r)
	items := make([]regionResponse, 0, len(regions))

	for i := range regions {
		items = append(items, toRegionResponse(&regions[i], project, host))
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(x regionResponse) string { return x.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, regionListResponse{
		Kind:          "compute#regionList",
		ID:            "projects/" + project + "/regions",
		Items:         page,
		NextPageToken: next,
		SelfLink:      host + "/compute/v1/projects/" + project + "/regions",
	})
}

func listZones(w http.ResponseWriter, r *http.Request, project string, regions []computedriver.GCPRegion) {
	host := hostFromRequest(r)
	items := make([]zoneResponse, 0, len(regions)*avgZonesPerRegion)

	for i := range regions {
		for _, z := range regions[i].Zones {
			items = append(items, toZoneResponse(z, project, host))
		}
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(x zoneResponse) string { return x.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, zoneListResponse{
		Kind:          "compute#zoneList",
		ID:            "projects/" + project + "/zones",
		Items:         page,
		NextPageToken: next,
		SelfLink:      host + "/compute/v1/projects/" + project + "/zones",
	})
}

// serveScopeResource answers zones.get / regions.get for a bare zone/region
// path; names outside the catalog are 404, as in the real API.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveScopeResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	catalog, ok := h.locations()
	if r.Method != http.MethodGet || !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	host := hostFromRequest(r)

	if rp.Scope == gcprest.ScopeRegions {
		region, err := catalog.GetRegionGCP(rp.Project, rp.ScopeName)
		if writeIfErr(w, err) {
			gcprest.WriteJSON(w, http.StatusOK, toRegionResponse(&region, rp.Project, host))
		}

		return
	}

	if writeIfErr(w, catalog.CheckZoneGCP(rp.Project, rp.ScopeName)) {
		gcprest.WriteJSON(w, http.StatusOK, toZoneResponse(rp.ScopeName, rp.Project, host))
	}
}

func toZoneResponse(zone, project, host string) zoneResponse {
	base := host + "/compute/v1/projects/" + project

	return zoneResponse{
		Kind:                  "compute#zone",
		ID:                    numericID("zone/" + zone),
		CreationTimestamp:     scopeCreationTimestamp,
		Name:                  zone,
		Description:           zone,
		Status:                statusUp,
		Region:                base + "/regions/" + regionFromZone(zone),
		SelfLink:              base + "/zones/" + zone,
		AvailableCPUPlatforms: []string{defaultCPUPlatform},
	}
}

func toRegionResponse(region *computedriver.GCPRegion, project, host string) regionResponse {
	base := host + "/compute/v1/projects/" + project

	zones := make([]string, 0, len(region.Zones))
	for _, z := range region.Zones {
		zones = append(zones, base+"/zones/"+z)
	}

	return regionResponse{
		Kind:              "compute#region",
		ID:                numericID("region/" + region.Name),
		CreationTimestamp: scopeCreationTimestamp,
		Name:              region.Name,
		Description:       region.Name,
		Status:            statusUp,
		SelfLink:          base + "/regions/" + region.Name,
		Zones:             zones,
		Quotas: []regionQuota{
			{Metric: "CPUS", Limit: 24},
			{Metric: "DISKS_TOTAL_GB", Limit: 4096},
			{Metric: "INSTANCES", Limit: 24000},
			{Metric: "IN_USE_ADDRESSES", Limit: 8},
		},
	}
}
