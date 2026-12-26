package compute

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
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

// Zone letter sets shared by most regions.
const (
	lettersABC = "abc"
	lettersBCD = "bcd"
)

// regionSpec is one region in the catalog with the zone letters GCP publishes.
type regionSpec struct {
	name    string
	letters string
}

// regionCatalog is the set of real GCP regions and their zones. zones.get /
// regions.get 404 for anything outside it, as the real API does.
var regionCatalog = []regionSpec{ //nolint:gochecknoglobals // static lookup table
	{"africa-south1", lettersABC},
	{"asia-east1", lettersABC},
	{"asia-east2", lettersABC},
	{"asia-northeast1", lettersABC},
	{"asia-northeast2", lettersABC},
	{"asia-northeast3", lettersABC},
	{"asia-south1", lettersABC},
	{"asia-south2", lettersABC},
	{"asia-southeast1", lettersABC},
	{"asia-southeast2", lettersABC},
	{"asia-southeast3", lettersABC},
	{"australia-southeast1", lettersABC},
	{"australia-southeast2", lettersABC},
	{"europe-central2", lettersABC},
	{"europe-north1", lettersABC},
	{"europe-north2", lettersABC},
	{"europe-southwest1", lettersABC},
	{"europe-west1", lettersBCD},
	{"europe-west10", lettersABC},
	{"europe-west12", lettersABC},
	{"europe-west2", lettersABC},
	{"europe-west3", lettersABC},
	{"europe-west4", lettersABC},
	{"europe-west6", lettersABC},
	{"europe-west8", lettersABC},
	{"europe-west9", lettersABC},
	{"me-central1", lettersABC},
	{"me-central2", lettersABC},
	{"me-west1", lettersABC},
	{"northamerica-northeast1", lettersABC},
	{"northamerica-northeast2", lettersABC},
	{"northamerica-south1", lettersABC},
	{"southamerica-east1", lettersABC},
	{"southamerica-west1", lettersABC},
	{"us-central1", "abcf"},
	{"us-east1", lettersBCD},
	{"us-east4", lettersABC},
	{"us-east5", lettersABC},
	{"us-south1", lettersABC},
	{"us-west1", lettersABC},
	{"us-west2", lettersABC},
	{"us-west3", lettersABC},
	{"us-west4", lettersABC},
}

func findRegion(name string) (regionSpec, bool) {
	for _, r := range regionCatalog {
		if r.name == name {
			return r, true
		}
	}

	return regionSpec{}, false
}

// aiZoneSuffixes returns the published AI zone suffixes for a region.
// See https://cloud.google.com/compute/docs/regions-zones#ai-zones.
func aiZoneSuffixes(region string) []string {
	switch region {
	case "europe-west4", "us-central1":
		return []string{"ai1a"}
	case "us-south1":
		return []string{"ai1b"}
	default:
		return nil
	}
}

// zoneNames returns the region's zone names, e.g. "us-central1-a" and any
// published AI zones such as "us-central1-ai1a".
func (r regionSpec) zoneNames() []string {
	out := make([]string, 0, len(r.letters))
	for _, l := range r.letters {
		out = append(out, r.name+"-"+string(l))
	}

	for _, suffix := range aiZoneSuffixes(r.name) {
		out = append(out, r.name+"-"+suffix)
	}

	return out
}

func zoneKnown(zone string) bool {
	region, ok := findRegion(regionFromZone(zone))
	if !ok {
		return false
	}

	for _, z := range region.zoneNames() {
		if z == zone {
			return true
		}
	}

	return false
}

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
	items := make([]regionResponse, 0, len(regionCatalog))

	for _, spec := range regionCatalog {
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
	items := make([]zoneResponse, 0, len(regionCatalog)*avgZonesPerRegion)

	for _, spec := range regionCatalog {
		for _, z := range spec.zoneNames() {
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
		spec, ok := findRegion(rp.ScopeName)
		if !ok {
			scopeNotFound(w, rp)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, toRegionResponse(spec, rp.Project, host))

		return
	}

	if !zoneKnown(rp.ScopeName) {
		scopeNotFound(w, rp)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toZoneResponse(rp.ScopeName, rp.Project, host))
}

//nolint:gocritic // rp is a request-scoped value
func scopeNotFound(w http.ResponseWriter, rp gcprest.ResourcePath) {
	gcprest.WriteError(w, http.StatusNotFound, "notFound",
		"The resource 'projects/"+rp.Project+"/"+rp.Scope+"/"+rp.ScopeName+"' was not found")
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

func toRegionResponse(spec regionSpec, project, host string) regionResponse {
	base := host + "/compute/v1/projects/" + project

	zones := spec.zoneNames()
	for i := range zones {
		zones[i] = base + "/zones/" + zones[i]
	}

	return regionResponse{
		Kind:              "compute#region",
		ID:                numericID("region/" + spec.name),
		CreationTimestamp: scopeCreationTimestamp,
		Name:              spec.name,
		Description:       spec.name,
		Status:            statusUp,
		SelfLink:          base + "/regions/" + spec.name,
		Zones:             zones,
		Quotas: []regionQuota{
			{Metric: "CPUS", Limit: 24},
			{Metric: "DISKS_TOTAL_GB", Limit: 4096},
			{Metric: "INSTANCES", Limit: 24000},
			{Metric: "IN_USE_ADDRESSES", Limit: 8},
		},
	}
}
