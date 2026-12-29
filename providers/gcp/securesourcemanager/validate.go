package securesourcemanager

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
)

// validateRepository checks that a new repository names the instance that hosts
// it. Whether that instance exists is not checked: Terraform may pass a name
// with the project number, which would not match the stored name.
// https://cloud.google.com/secure-source-manager/docs/reference/rest/v1/projects.locations.repositories
func validateRepository(fields map[string]json.RawMessage) error {
	var instance string
	if json.Unmarshal(fields["instance"], &instance) != nil || instance == "" {
		return gcperr.Invalid("repository must set the instance it is hosted in")
	}

	return nil
}
