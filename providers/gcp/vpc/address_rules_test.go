package vpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestGCPAddressInsertRules(t *testing.T) {
	const (
		global, region = driver.GCPScopeGlobal, "us-central1"

		notValid = "Not a valid value for this field."
		tier     = "Invalid value for field 'resource.networkTier': 'STANDARD'. "
		prefix   = "Invalid value for field 'resource.prefixLength': ''. A VPC_PEERING range needs a prefixLength between 8 and 29."
	)

	check := func(scope, name, body string) error {
		return newTestMock().CheckGCPAddressInsert(context.Background(),
			driver.GCPAddress{Project: "p", Scope: scope, Name: name, Body: json.RawMessage(body)})
	}

	for name, tc := range map[string]struct{ scope, address, body, want string }{
		"empty":             {region, "a", `{}`, ""},
		"standard external": {region, "a", `{"networkTier":"STANDARD","address":"34.1.1.1"}`, ""},
		"peering range":     {global, "a", `{"purpose":"VPC_PEERING","network":"n","prefixLength":29}`, ""},
		"name first":        {region, "", `{"address":"x"}`, "name required"},
		"ip first": {region, "a", `{"address":"x","addressType":"SOME"}`,
			"Invalid value for field 'resource.address': 'x'. Must be a valid IPv4 or IPv6 address."},
		"type": {region, "a", `{"addressType":"SOME","networkTier":"SOME"}`,
			"Invalid value for field 'resource.addressType': 'SOME'. " + notValid},
		"tier":            {region, "a", `{"networkTier":"SOME"}`, "Invalid value for field 'resource.networkTier': 'SOME'. " + notValid},
		"version":         {region, "a", `{"ipVersion":"IPV5"}`, "Invalid value for field 'resource.ipVersion': 'IPV5'. " + notValid},
		"purpose":         {region, "a", `{"purpose":"SOME"}`, "Invalid value for field 'resource.purpose': 'SOME'. " + notValid},
		"prefix":          {region, "a", `{"prefixLength":129}`, "Invalid value for field 'resource.prefixLength': '129'. Must be between 0 and 128."},
		"standard global": {global, "a", `{"networkTier":"STANDARD","addressType":"INTERNAL"}`, tier + "Global addresses must use PREMIUM."},
		"standard internal": {region, "a", `{"networkTier":"STANDARD","addressType":"INTERNAL"}`,
			tier + "Internal addresses must use PREMIUM."},
		"regional purpose on global": {global, "a", `{"purpose":"GCE_ENDPOINT"}`,
			"Invalid value for field 'resource.purpose': 'GCE_ENDPOINT'. This purpose is only valid for regional addresses."},
		"global purpose on regional": {region, "a", `{"purpose":"PRIVATE_SERVICE_CONNECT"}`,
			"Invalid value for field 'resource.purpose': 'PRIVATE_SERVICE_CONNECT'. This purpose is only valid for global addresses."},
		"peering without prefix":  {global, "a", `{"purpose":"VPC_PEERING","network":"n"}`, prefix},
		"peering prefix too long": {global, "a", `{"purpose":"VPC_PEERING","network":"n","prefixLength":30}`, prefix},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, check(tc.scope, tc.address, tc.body), tc.want)
		})
	}

	wantMissingNetwork(t, check(global, "a", `{"purpose":"VPC_PEERING"}`))
}
