package vpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestInsertGCPAddressRules: InsertGCPAddress refuses a bad address itself.
func TestInsertGCPAddressRules(t *testing.T) {
	const global, region = driver.GCPScopeGlobal, "us-central1"

	for want, tc := range map[string]struct{ scope, body string }{
		"Must be a valid IPv4 or IPv6 address": {region, `{"address":"banana"}`},
		"Global addresses must use PREMIUM":    {global, `{"networkTier":"STANDARD"}`},
		"Internal addresses must use PREMIUM":  {region, `{"networkTier":"STANDARD","addressType":"INTERNAL"}`},
		"only valid for regional addresses":    {global, `{"purpose":"GCE_ENDPOINT"}`},
		"only valid for global addresses":      {region, `{"purpose":"PRIVATE_SERVICE_CONNECT"}`},
		"resource.addressType":                 {region, `{"addressType":"SOME"}`},
	} {
		err := newTestMock().InsertGCPAddress(context.Background(),
			driver.GCPAddress{Project: "p", Scope: tc.scope, Name: "a", Body: json.RawMessage(tc.body)})
		wantRefusal(t, err, want)
	}
}
