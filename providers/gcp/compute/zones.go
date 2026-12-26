package compute

import (
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.GCPLocationCatalog = (*Mock)(nil)

// Zone letter sets shared by most regions.
const (
	lettersABC = "abc"
	lettersBCD = "bcd"
)

// The regions that have AI zones.
const (
	regionEuropeWest4 = "europe-west4"
	regionUSCentral1  = "us-central1"
	regionUSSouth1    = "us-south1"
)

// regionSpec is one region in the catalog with the zone letters GCP publishes.
type regionSpec struct {
	name    string
	letters string
}

// regionCatalog is the set of real GCP regions and their zones.
func regionCatalog() []regionSpec {
	return []regionSpec{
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
		{regionEuropeWest4, lettersABC},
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
		{regionUSCentral1, "abcf"},
		{"us-east1", lettersBCD},
		{"us-east4", lettersABC},
		{"us-east5", lettersABC},
		{regionUSSouth1, lettersABC},
		{"us-west1", lettersABC},
		{"us-west2", lettersABC},
		{"us-west3", lettersABC},
		{"us-west4", lettersABC},
	}
}

// aiZoneSuffixes returns the published AI zone suffixes for a region.
// See https://cloud.google.com/compute/docs/regions-zones#ai-zones.
func aiZoneSuffixes(region string) []string {
	switch region {
	case regionEuropeWest4, regionUSCentral1:
		return []string{"ai1a"}
	case regionUSSouth1:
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

func findRegion(name string) (driver.GCPRegion, bool) {
	for _, r := range regionCatalog() {
		if r.name == name {
			return driver.GCPRegion{Name: r.name, Zones: r.zoneNames()}, true
		}
	}

	return driver.GCPRegion{}, false
}

// RegionsGCP returns every region with its zones.
func (*Mock) RegionsGCP() []driver.GCPRegion {
	specs := regionCatalog()
	out := make([]driver.GCPRegion, 0, len(specs))

	for _, r := range specs {
		out = append(out, driver.GCPRegion{Name: r.name, Zones: r.zoneNames()})
	}

	return out
}

// GetRegionGCP returns the region of the given name.
func (*Mock) GetRegionGCP(project, name string) (driver.GCPRegion, error) {
	region, ok := findRegion(name)
	if !ok {
		return driver.GCPRegion{}, resourceNotFound("projects/" + project + "/regions/" + name)
	}

	return region, nil
}

// CheckZoneGCP rejects a zone that does not exist.
func (*Mock) CheckZoneGCP(project, zone string) error {
	if i := strings.LastIndex(zone, "-"); i > 0 {
		region, _ := findRegion(zone[:i])
		if slices.Contains(region.Zones, zone) {
			return nil
		}
	}

	return resourceNotFound("projects/" + project + "/zones/" + zone)
}

// CheckInstanceGroupManagerScopeGCP rejects a managed instance group scope that
// is neither a zone nor a region, or that does not exist.
func (m *Mock) CheckInstanceGroupManagerScopeGCP(project, scopeType, scope string) error {
	switch scopeType {
	case driver.GCPScopeRegions:
		_, err := m.GetRegionGCP(project, scope)
		return err
	case driver.GCPScopeZones:
		return m.CheckZoneGCP(project, scope)
	default:
		return cerrors.New(cerrors.InvalidArgument, "instance group managers must be created in a zone or region")
	}
}
