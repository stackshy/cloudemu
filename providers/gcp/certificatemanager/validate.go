package certificatemanager

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
)

// validateCertificate checks that a new certificate is either managed or
// self-managed.
// https://cloud.google.com/certificate-manager/docs/reference/certificate-manager/rest/v1/projects.locations.certificates
func validateCertificate(fields map[string]json.RawMessage) error {
	managed, self := isSet(fields["managed"]), isSet(fields["selfManaged"])

	switch {
	case managed && self:
		return gcperr.Invalid("certificate must set exactly one of managed or self_managed, not both")
	case !managed && !self:
		return gcperr.Invalid("certificate must set one of managed or self_managed")
	default:
		return nil
	}
}

func isSet(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
