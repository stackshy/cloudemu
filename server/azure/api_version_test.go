package azure_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestMissingAPIVersionOnUnknownPath: ARM asks for api-version before it looks
// at the resource provider, so a path nothing serves answers 400
// MissingApiVersionParameter, not 501.
func TestMissingAPIVersionOnUnknownPath(t *testing.T) {
	ts := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	defer ts.Close()

	for _, path := range []string{
		"/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/rg/providers/Microsoft.Frob/widgets/w",
		"/subscriptions/00000000-0000-0000-0000-000000000000/frobs",
		"/providers/Microsoft.Frob/operations",
		"/tenants/t/frobs",
	} {
		expectMissingAPIVersion(t, ts, path)
	}
}

// TestMissingAPIVersionOnServedPath: so does a path a handler serves, the ones
// of ARM itself and the operation polls included.
func TestMissingAPIVersionOnServedPath(t *testing.T) {
	ts := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	defer ts.Close()

	const sub = "/subscriptions/00000000-0000-0000-0000-000000000000"

	for _, path := range []string{
		"/subscriptions",
		"/tenants",
		sub,
		sub + "/resourcegroups",
		sub + "/resourcegroups/rg",
		sub + "/resourcegroups/rg/resources",
		sub + "/resourcegroups/rg/providers/Microsoft.Authorization/locks/l",
		sub + "/resourcegroups/rg/providers/Microsoft.Resources/deployments/d",
		sub + "/resourcegroups/rg/providers/Microsoft.Resources/deployments/d/operationStatuses/op",
		sub + "/resourcegroups/rg/providers/Microsoft.Network/virtualNetworks/v",
		sub + "/resources",
		sub + "/tagNames",
		sub + "/providers",
		sub + "/providers/Microsoft.Storage/register",
		sub + "/providers/Microsoft.Resources/tags/default",
		sub + "/providers/Microsoft.Insights/activityLogs",
		sub + "/operationresults/rg1",
	} {
		expectMissingAPIVersion(t, ts, path)
	}
}

func expectMissingAPIVersion(t *testing.T, ts *httptest.Server, path string) {
	t.Helper()

	servetest.Expect(t, nil, path, func() error {
		resp, err := ts.Client().Get(ts.URL + path)
		if err != nil {
			return err
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}

		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "MissingApiVersionParameter") {
			return fmt.Errorf("GET %s: %d %s, want 400 MissingApiVersionParameter", path, resp.StatusCode, body)
		}

		return nil
	})
}

// TestVaultRequiresAPIVersion: the Key Vault data plane refuses a call without
// api-version in its own error format, after the bearer challenge.
func TestVaultRequiresAPIVersion(t *testing.T) {
	ts := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	defer ts.Close()

	for _, c := range []struct {
		name, query, token string
		status             int
		want               string
	}{
		{"no version", "", "Bearer t", http.StatusBadRequest, `"code":"BadParameter","message":"api-version must be specified"`},
		{"no token", "", "", http.StatusUnauthorized, "Unauthorized"},
		{"both", "?api-version=7.4", "Bearer t", http.StatusNotFound, "SecretNotFound"},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/vault1/secrets/none"+c.query, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		if c.token != "" {
			req.Header.Set("Authorization", c.token)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()

		if err != nil || resp.StatusCode != c.status || !strings.Contains(string(body), c.want) {
			t.Errorf("%s: %d %s (err %v), want %d %s", c.name, resp.StatusCode, body, err, c.status, c.want)
		}
	}
}
