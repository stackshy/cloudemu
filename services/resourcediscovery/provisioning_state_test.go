package resourcediscovery_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

func TestProvisioningStateDefault(t *testing.T) {
	type state string

	for _, tt := range []struct {
		props map[string]any
		want  string
	}{
		{want: "Succeeded"},
		{props: map[string]any{"provisioningState": ""}, want: "Succeeded"},
		{props: map[string]any{"provisioningState": state("")}, want: "Succeeded"},
		{props: map[string]any{"provisioningState": state("Creating")}, want: "Creating"},
	} {
		r := resourcediscovery.Resource{Properties: tt.props}
		if got := r.ProvisioningState(); got != tt.want {
			t.Errorf("ProvisioningState() of %#v = %q, want %q", tt.props, got, tt.want)
		}
	}
}
