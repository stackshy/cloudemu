package dataplex

import (
	"encoding/json"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
)

// validateZone checks the type and resourceSpec.locationType of a zone. A patch
// that leaves them out passes, so an unrelated update is not blocked.
// https://cloud.google.com/dataplex/docs/reference/rest/v1/projects.locations.lakes.zones
func validateZone(fields map[string]json.RawMessage) error {
	if raw, ok := fields["type"]; ok && !oneOf(raw, "RAW", "CURATED") {
		return gcperr.Invalid("zone type is required and must be one of RAW, CURATED")
	}

	if raw, ok := resourceSpec(fields)["locationType"]; ok && !oneOf(raw, "SINGLE_REGION", "MULTI_REGION") {
		return gcperr.Invalid("zone resourceSpec.locationType is required and must be one of SINGLE_REGION, MULTI_REGION")
	}

	return nil
}

// validateAsset checks the resourceSpec.type of an asset. A patch that leaves
// it out passes.
// https://cloud.google.com/dataplex/docs/reference/rest/v1/projects.locations.lakes.zones.assets
func validateAsset(fields map[string]json.RawMessage) error {
	if raw, ok := resourceSpec(fields)["type"]; ok && !oneOf(raw, "STORAGE_BUCKET", "BIGQUERY_DATASET") {
		return gcperr.Invalid("asset resourceSpec.type is required and must be one of STORAGE_BUCKET, BIGQUERY_DATASET")
	}

	return nil
}

// resourceSpec is the resourceSpec object of a body, nil when it has none.
func resourceSpec(fields map[string]json.RawMessage) map[string]json.RawMessage {
	var spec map[string]json.RawMessage
	if json.Unmarshal(fields["resourceSpec"], &spec) != nil {
		return nil
	}

	return spec
}

// oneOf reports whether raw is one of names, or the proto number of one. The
// numbers of these enums start at 1, in the order of names.
func oneOf(raw json.RawMessage, names ...string) bool {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		return slices.Contains(names, name)
	}

	var number int

	return json.Unmarshal(raw, &number) == nil && number >= 1 && number <= len(names)
}
