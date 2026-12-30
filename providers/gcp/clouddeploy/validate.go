package clouddeploy

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
)

// validateTarget checks that a new target sets exactly one place to deploy to.
// https://cloud.google.com/deploy/docs/api/reference/rest/v1/projects.locations.targets
func validateTarget(fields map[string]json.RawMessage) error {
	count := 0

	for _, k := range []string{"gke", "anthosCluster", "run", "multiTarget", "customTarget"} {
		if _, ok := fields[k]; ok {
			count++
		}
	}

	if count != 1 {
		return gcperr.Invalid("exactly one of gke, anthosCluster, run, multiTarget, customTarget must be set")
	}

	return nil
}
