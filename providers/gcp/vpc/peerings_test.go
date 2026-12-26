package vpc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestGCPPeeringRules(t *testing.T) {
	const (
		badStackType = "Invalid value for field 'networkPeering.stackType': 'IPV6_ONLY'. Must be IPV4_ONLY or IPV4_IPV6."
		badStrategy  = "Invalid value for field 'networkPeering.updateStrategy': 'FAST'. Must be INDEPENDENT or CONSENSUS."
	)

	for name, tc := range map[string]struct {
		spec                   driver.GCPPeeringSpec
		wantInsert, wantChange string
	}{
		"valid":   {spec: driver.GCPPeeringSpec{Name: "p1", StackType: "IPV4_IPV6", UpdateStrategy: "UNSPECIFIED"}},
		"no name": {spec: driver.GCPPeeringSpec{StackType: "IPV6_ONLY"}, wantInsert: "peering name required", wantChange: "peering name required"},
		"stack before name": {
			spec:       driver.GCPPeeringSpec{Name: "Bad", StackType: "IPV6_ONLY"},
			wantInsert: badStackType, wantChange: badStackType,
		},
		"strategy": {spec: driver.GCPPeeringSpec{Name: "p1", UpdateStrategy: "FAST"}, wantInsert: badStrategy, wantChange: badStrategy},
		"bad name": {
			spec:       driver.GCPPeeringSpec{Name: "Bad", NameField: "networkPeering.name"},
			wantInsert: "Invalid value for field 'networkPeering.name': 'Bad'. Must be a match of regex '" + nameRegex + "'",
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()

			wantRefusal(t, m.CheckGCPPeeringInsert(context.Background(), &tc.spec), tc.wantInsert)
			wantRefusal(t, m.CheckGCPPeeringChange(context.Background(), &tc.spec), tc.wantChange)
		})
	}
}
