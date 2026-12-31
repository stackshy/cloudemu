package resourcediscovery_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

func TestProvisioningStateDefault(t *testing.T) {
	for want, props := range map[string]map[string]any{
		"Succeeded": nil,
		"Creating":  {"provisioningState": "Creating"},
	} {
		r := resourcediscovery.Resource{Properties: props}
		if got := r.ProvisioningState(); got != want {
			t.Errorf("ProvisioningState() = %q, want %q", got, want)
		}
	}
}
