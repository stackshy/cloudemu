package vpc

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// wantRefusal checks that err is InvalidArgument with the message want, or nil
// when want is empty.
func wantRefusal(t *testing.T, err error, want string) {
	t.Helper()

	if want == "" {
		if err != nil {
			t.Errorf("refused: %v", err)
		}

		return
	}

	if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != want {
		t.Errorf("err = %v, want InvalidArgument %q", err, want)
	}
}

func TestGCPNetworkRules(t *testing.T) {
	const (
		badName   = "Invalid value for field 'resource.name': 'Bad'. Must be a match of regex '" + nameRegex + "'"
		badLegacy = "Invalid value for field 'resource.IPv4Range': '10.0.0.0/8'. " +
			"Legacy networks can no longer be created. Set autoCreateSubnetworks to create a VPC network."
		badMTU     = "Invalid value for field 'resource.mtu': '1299'. Must be between 1300 and 8896."
		badRouting = "Invalid value for field 'resource.routingConfig.routingMode': 'LOCAL'. Must be REGIONAL or GLOBAL."
		badOrder   = "Invalid value for field 'resource.networkFirewallPolicyEnforcementOrder': 'FIRST'. " +
			"Must be BEFORE_CLASSIC_FIREWALL or AFTER_CLASSIC_FIREWALL."
	)

	for name, tc := range map[string]struct {
		spec                  driver.GCPNetworkSpec
		wantInsert, wantPatch string
	}{
		"valid": {spec: driver.GCPNetworkSpec{
			Name: "n1", MTU: 1300, RoutingMode: "GLOBAL", FirewallPolicyOrder: "BEFORE_CLASSIC_FIREWALL",
		}},
		"no name":     {spec: driver.GCPNetworkSpec{}, wantInsert: "name required"},
		"name first":  {spec: driver.GCPNetworkSpec{Name: "Bad", IPv4Range: "10.0.0.0/8"}, wantInsert: badName},
		"legacy":      {spec: driver.GCPNetworkSpec{Name: "n1", IPv4Range: "10.0.0.0/8"}, wantInsert: badLegacy},
		"mtu":         {spec: driver.GCPNetworkSpec{Name: "n1", MTU: 1299}, wantInsert: badMTU, wantPatch: badMTU},
		"routing":     {spec: driver.GCPNetworkSpec{Name: "n1", RoutingMode: "LOCAL"}, wantInsert: badRouting, wantPatch: badRouting},
		"order field": {spec: driver.GCPNetworkSpec{Name: "n1", FirewallPolicyOrder: "FIRST"}, wantInsert: badOrder, wantPatch: badOrder},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()

			wantRefusal(t, m.CheckGCPNetworkInsert(context.Background(), &tc.spec), tc.wantInsert)
			wantRefusal(t, m.CheckGCPNetworkPatch(context.Background(), &tc.spec), tc.wantPatch)
		})
	}
}
