package compute

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

// serveScopeList answers zones.list and regions.list.
func serveScopeList(w http.ResponseWriter, r *http.Request, project, scope string) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	if scope == gcprest.ScopeRegions {
		listRegions(w, r, project)
		return
	}

	listZones(w, r, project)
}

func listRegions(w http.ResponseWriter, r *http.Request, project string) {
	host := hostFromRequest(r)
	items := make([]regionResponse, 0, len(computedriver.GCPRegions()))

	for _, spec := range computedriver.GCPRegions() {
		items = append(items, toRegionResponse(spec, project, host))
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

func listZones(w http.ResponseWriter, r *http.Request, project string) {
	host := hostFromRequest(r)
	items := make([]zoneResponse, 0, len(computedriver.GCPRegions())*avgZonesPerRegion)

	for _, spec := range computedriver.GCPRegions() {
		for _, z := range spec.ZoneNames() {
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
func serveScopeResource(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	host := hostFromRequest(r)

	if rp.Scope == gcprest.ScopeRegions {
		spec, ok := computedriver.FindGCPRegion(rp.ScopeName)
		if !ok {
			scopeNotFound(w, rp)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, toRegionResponse(spec, rp.Project, host))

		return
	}

	if !computedriver.KnownGCPZone(rp.ScopeName) {
		scopeNotFound(w, rp)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toZoneResponse(rp.ScopeName, rp.Project, host))
}

//nolint:gocritic // rp is a request-scoped value
func scopeNotFound(w http.ResponseWriter, rp gcprest.ResourcePath) {
	gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "The resource 'projects/"+rp.Project+"/"+rp.Scope+"/"+rp.ScopeName+"' was not found"))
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

func toRegionResponse(spec computedriver.GCPRegion, project, host string) regionResponse {
	base := host + "/compute/v1/projects/" + project

	zones := spec.ZoneNames()
	for i := range zones {
		zones[i] = base + "/zones/" + zones[i]
	}

	return regionResponse{
		Kind:              "compute#region",
		ID:                numericID("region/" + spec.Name),
		CreationTimestamp: scopeCreationTimestamp,
		Name:              spec.Name,
		Description:       spec.Name,
		Status:            statusUp,
		SelfLink:          base + "/regions/" + spec.Name,
		Zones:             zones,
		Quotas: []regionQuota{
			{Metric: "CPUS", Limit: 24},
			{Metric: "DISKS_TOTAL_GB", Limit: 4096},
			{Metric: "INSTANCES", Limit: 24000},
			{Metric: "IN_USE_ADDRESSES", Limit: 8},
		},
	}
}
