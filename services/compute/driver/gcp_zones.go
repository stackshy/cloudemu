package driver

import "strings"

// Zone letter sets shared by most regions.
const (
	lettersABC = "abc"
	lettersBCD = "bcd"
)

// GCPRegion is one Google Cloud region with the letters of its zones.
type GCPRegion struct {
	Name    string
	letters string
}

// GCPRegions is the set of real Google Cloud regions and their zones. Nothing
// exists in a region or zone outside it.
func GCPRegions() []GCPRegion {
	return []GCPRegion{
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
}

// FindGCPRegion looks up a region by name.
func FindGCPRegion(name string) (GCPRegion, bool) {
	for _, r := range GCPRegions() {
		if r.Name == name {
			return r, true
		}
	}

	return GCPRegion{}, false
}

// ZoneNames returns the names of the zones, such as "us-central1-a".
func (r GCPRegion) ZoneNames() []string {
	out := make([]string, 0, len(r.letters))
	for _, l := range r.letters {
		out = append(out, r.Name+"-"+string(l))
	}

	return out
}

// aiZone is the published AI zone of a region, "" when it has none. A request may
// name it, but zones.list and regions.get leave it out, because a project does
// not see AI zones by default.
// See https://cloud.google.com/compute/docs/regions-zones#ai-zones.
func aiZone(region string) string {
	switch region {
	case "europe-west4", "us-central1":
		return "ai1a"
	case "us-south1":
		return "ai1b"
	default:
		return ""
	}
}

// KnownGCPZone reports whether zone is a zone of Google Cloud, AI zones
// included.
func KnownGCPZone(zone string) bool {
	i := strings.LastIndex(zone, "-")
	if i < 0 {
		return false
	}

	region, ok := FindGCPRegion(zone[:i])

	if !ok {
		return false
	}

	suffix := zone[i+1:]

	return suffix != "" && (suffix == aiZone(region.Name) || len(suffix) == 1 && strings.Contains(region.letters, suffix))
}
