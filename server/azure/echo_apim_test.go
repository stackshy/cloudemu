package azure_test

import (
	"reflect"
	"strings"
	"testing"
)

// TestEchoAPIMServiceRoundTripsProperties guards the API Management bypass of
// the property overlay: the service handler stores properties verbatim, so a
// fully populated service must read back exactly as sent, on create and GET.
func TestEchoAPIMServiceRoundTripsProperties(t *testing.T) {
	ts, c := echoTestServer(t)
	svc := ts.URL + "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.ApiManagement/service/svc1?api-version=2022-08-01"

	sent := map[string]any{
		"publisherEmail":              "a@b.c",
		"publisherName":               "pub",
		"virtualNetworkType":          "External",
		"virtualNetworkConfiguration": map[string]any{"subnetResourceId": "/subscriptions/x/subnets/s"},
		"customProperties":            map[string]any{"Microsoft.WindowsAzure.ApiManagement.Gateway.Security.Protocols.Tls10": "false"},
		"hostnameConfigurations": []any{
			map[string]any{"type": "Proxy", "hostName": "api.x.com", "defaultSslBinding": true},
		},
		"notificationSenderEmail": "n@b.c",
		"someFutureField":         map[string]any{"z": float64(1)},
	}

	created := putJSON(t, c, svc, map[string]any{
		"location": "eastus", "sku": map[string]any{"name": "Developer", "capacity": 1}, "properties": sent,
	})

	for name, got := range map[string]map[string]any{"create": props(t, created), "get": props(t, getJSON(t, c, svc))} {
		for k, want := range sent {
			if !reflect.DeepEqual(got[k], want) {
				t.Errorf("%s: property %s = %v, want %v", name, k, got[k], want)
			}
		}
	}
}

// TestEchoAPIMDoesNotLeakNamedValueSecret confirms the overlay does not echo a
// secret named value's value back on create, GET or list.
func TestEchoAPIMDoesNotLeakNamedValueSecret(t *testing.T) {
	ts, c := echoTestServer(t)
	base := ts.URL + "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.ApiManagement/service/svc1"

	putJSON(t, c, base+"?api-version=2022-08-01", map[string]any{
		"location": "eastus", "sku": map[string]any{"name": "Developer", "capacity": 1},
		"properties": map[string]any{"publisherEmail": "a@b.c", "publisherName": "pub"},
	})

	nv := base + "/namedValues/nv1?api-version=2022-08-01"
	created := putJSON(t, c, nv, map[string]any{
		"properties": map[string]any{"displayName": "nv1", "value": "s3cret", "secret": true},
	})

	if _, ok := props(t, created)["value"]; ok {
		t.Error("create response leaked secret named value")
	}

	if _, ok := props(t, getJSON(t, c, nv))["value"]; ok {
		t.Error("GET leaked secret named value")
	}

	raw := getRawBody(t, c, base+"/namedValues?api-version=2022-08-01")
	if strings.Contains(string(raw), "s3cret") {
		t.Errorf("list leaked secret named value: %s", raw)
	}
}
