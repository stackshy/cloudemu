package subscriptions

import "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"

// The keys a location and a paired region share.
const (
	keyID   = "id"
	keyName = "name"
)

// locations renders the geo-location list for subscription id in the ARM shape
// (Location objects with id/name/displayName/regionalDisplayName/metadata).
func locations(subscriptionID string) []map[string]any {
	base := basePath + "/" + subscriptionID + "/locations/"
	regions := driver.Regions()
	out := make([]map[string]any, 0, len(regions))

	for i := range regions {
		reg := &regions[i]
		out = append(out, map[string]any{
			keyID:                 base + reg.Name,
			keyName:               reg.Name,
			"type":                "Region",
			"displayName":         reg.DisplayName,
			"regionalDisplayName": reg.RegionalDisplayName,
			"subscriptionId":      subscriptionID,
			"metadata": map[string]any{
				"regionType":       "Physical",
				"regionCategory":   "Recommended",
				"geography":        reg.Geography,
				"geographyGroup":   reg.GeographyGroup,
				"longitude":        reg.Longitude,
				"latitude":         reg.Latitude,
				"physicalLocation": reg.PhysicalLocation,
				"pairedRegion":     pairedRegions(base, reg.PairedRegion),
			},
		})
	}

	return out
}

// pairedRegions is a region's pair list; regions without a pair report an
// empty list, as ARM does.
func pairedRegions(base, paired string) []map[string]any {
	if paired == "" {
		return []map[string]any{}
	}

	return []map[string]any{{keyName: paired, keyID: base + paired}}
}
