package networkconnectivity

import (
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// validateSpokeLink checks that a new spoke links exactly one kind of resource.
// https://cloud.google.com/network-connectivity/docs/reference/networkconnectivity/rest/v1/projects.locations.spokes
func validateSpokeLink(fields map[string]json.RawMessage) error {
	count := 0

	for _, k := range []string{
		"linkedVpcNetwork", "linkedVpnTunnels", "linkedInterconnectAttachments", "linkedRouterApplianceInstances",
	} {
		if _, ok := fields[k]; ok {
			count++
		}
	}

	if count != 1 {
		return cerrors.New(cerrors.InvalidArgument,
			"a spoke must set exactly one of linkedVpcNetwork, linkedVpnTunnels, "+
				"linkedInterconnectAttachments, linkedRouterApplianceInstances")
	}

	return nil
}
