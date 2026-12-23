package compute

import "encoding/json"

// versionSize is versions[].targetSize. calculated is output only.
type versionSize struct {
	Fixed      *flexInt `json:"fixed,omitempty"`
	Percent    *flexInt `json:"percent,omitempty"`
	Calculated int      `json:"calculated"`
}

// versionTargetSizes reports targetSize.calculated on every version, as GCP
// does: fixed as given, percent of the group size rounded up, and whatever is
// left for the version without a target. Terraform requires the block.
func versionTargetSizes(spec json.RawMessage, groupSize int) json.RawMessage {
	var body map[string]json.RawMessage

	var versions []map[string]json.RawMessage

	if json.Unmarshal(spec, &body) != nil || json.Unmarshal(body["versions"], &versions) != nil {
		return spec
	}

	sizes := make([]versionSize, len(versions))
	rest := groupSize

	for i, v := range versions {
		sizes[i] = sizeOfVersion(v["targetSize"], groupSize)
		rest -= sizes[i].Calculated
	}

	for i, v := range versions {
		if sizes[i].Fixed == nil && sizes[i].Percent == nil {
			sizes[i].Calculated = max(rest, 0)
		}

		v["targetSize"], _ = json.Marshal(sizes[i])
	}

	body["versions"], _ = json.Marshal(versions)

	out, err := json.Marshal(body)
	if err != nil {
		return spec
	}

	return out
}

func sizeOfVersion(raw json.RawMessage, groupSize int) versionSize {
	const hundred = 100

	var size versionSize
	if json.Unmarshal(raw, &size) != nil {
		return versionSize{}
	}

	switch {
	case size.Fixed != nil:
		size.Calculated = int(*size.Fixed)
	case size.Percent != nil:
		size.Calculated = (groupSize*int(*size.Percent) + hundred - 1) / hundred
	default:
		size.Calculated = 0
	}

	return size
}
