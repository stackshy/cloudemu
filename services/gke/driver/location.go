package driver

import "regexp"

var zoneRE = regexp.MustCompile(`^[a-z]+-[a-z]+\d+-[a-z]$`)

// defaultZoneSuffixes are the zones a regional cluster spans by default.
var defaultZoneSuffixes = []string{"a", "b", "c"} //nolint:gochecknoglobals // read-only table.

// IsZone reports whether location names a zone (us-central1-a) rather than a
// region (us-central1).
func IsZone(location string) bool { return zoneRE.MatchString(location) }

// RegionOf returns the region a zone or region location belongs to.
func RegionOf(location string) string {
	if IsZone(location) {
		return location[:len(location)-2]
	}

	return location
}

// DefaultLocations returns the zones a cluster or pool in location spans when
// the request names none: the zone itself for a zonal cluster, three zones of
// the region for a regional one.
func DefaultLocations(location string) []string {
	if IsZone(location) {
		return []string{location}
	}

	out := make([]string, 0, len(defaultZoneSuffixes))
	for _, s := range defaultZoneSuffixes {
		out = append(out, location+"-"+s)
	}

	return out
}
