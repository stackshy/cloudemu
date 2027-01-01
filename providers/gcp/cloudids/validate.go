package cloudids

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
)

// validateSeverity checks the severity of a new endpoint, a required enum.
// https://cloud.google.com/intrusion-detection-system/docs/reference/rest/v1/projects.locations.endpoints
func validateSeverity(fields map[string]json.RawMessage) error {
	raw, has := fields["severity"]
	if !has {
		return gcperr.Invalid("severity is required")
	}

	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return gcperr.Invalid("severity must be a string enum value")
	}

	switch name {
	case "INFORMATIONAL", "LOW", "MEDIUM", "HIGH", "CRITICAL":
		return nil
	case "", "SEVERITY_UNSPECIFIED":
		return gcperr.Invalid("severity is required")
	default:
		return gcperr.Invalid("severity must be one of INFORMATIONAL, LOW, MEDIUM, HIGH, CRITICAL")
	}
}
