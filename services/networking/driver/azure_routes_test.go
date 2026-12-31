package driver

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestAzureRouteValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		route AzureRoute
		ok    bool
	}{
		"internet":             {AzureRoute{NextHopType: "Internet"}, true},
		"appliance with an IP": {AzureRoute{NextHopType: "VirtualAppliance", NextHopIPAddress: "10.0.0.4"}, true},
		"unknown next hop":     {AzureRoute{NextHopType: "Teleport"}, false},
		"appliance without IP": {AzureRoute{NextHopType: "VirtualAppliance"}, false},
		"IP without appliance": {AzureRoute{NextHopType: "Internet", NextHopIPAddress: "10.0.0.4"}, false},
	} {
		if err := tc.route.Validate(); (err == nil) != tc.ok || (err != nil && !cerrors.IsInvalidArgument(err)) {
			t.Errorf("%s: err = %v, want ok %v", name, err, tc.ok)
		}
	}
}
