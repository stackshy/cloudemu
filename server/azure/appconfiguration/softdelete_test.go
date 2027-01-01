package appconfiguration_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// The paths and bodies are those of the ARM reference, sent through the whole
// Azure server so that routing and the gates are covered.
func TestWireSoftDelete(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	srv := httptest.NewServer(azureserver.New(azureserver.Drivers{
		AppConfiguration: cloudP.AppConfiguration, ResourceGroups: cloudP.ResourceGroups,
	}))
	t.Cleanup(srv.Close)

	const (
		sub     = "/subscriptions/123456789012"
		ns      = sub + "/providers/Microsoft.AppConfiguration"
		deleted = ns + "/locations/eastus/deletedConfigurationStores/wire-store"
		store   = sub + "/resourceGroups/rg1/providers/Microsoft.AppConfiguration/configurationStores/wire-store"
		body    = `{"location":"eastus","sku":{"name":"standard"}}`
	)

	for _, step := range []struct {
		name, method, path, body string
		status                   int
		want                     string
	}{
		{"group", "PUT", sub + "/resourceGroups/rg1", `{"location":"eastus"}`, 201, ""},
		{"name is free", "POST", ns + "/checkNameAvailability", `{"name":"wire-store"}`, 200, `"nameAvailable":true`},
		{"create", "PUT", store, body, 201, ""},
		{"delete", "DELETE", store, "", 200, ""},
		{"name is held", "POST", ns + "/locations/eastus/checkNameAvailability", `{"name":"wire-store"}`, 200, "AlreadyExists"},
		{"list", "GET", ns + "/deletedConfigurationStores", "", 200, `"configurationStoreId"`},
		{"get", "GET", deleted, "", 200, `"scheduledPurgeDate"`},
		{"create over it", "PUT", store, body, http.StatusConflict, ""},
		{"recover", "PUT", store, `{"location":"eastus","sku":{"name":"standard"},"properties":{"createMode":"Recover"}}`, 201, ""},
		{"delete again", "DELETE", store, "", 200, ""},
		{"longer purge path", "POST", deleted + "/purge/extra", "", 404, `"code":"InvalidResourceType"`},
		{"still there", "GET", deleted, "", 200, ""},
		{"purge", "POST", deleted + "/purge", "", 200, ""},
		{"gone", "GET", deleted, "", 404, ""},
		{"purge again", "POST", deleted + "/purge", "", 204, ""},
	} {
		status, raw := do(t, srv, step.method, step.path+apiVer, step.body)
		if status != step.status || !strings.Contains(string(raw), step.want) {
			t.Fatalf("%s: got %d %s, want %d %q", step.name, status, raw, step.status, step.want)
		}
	}
}
