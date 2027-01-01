package chaosstudio_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func TestWireTargetTypes(t *testing.T) {
	const base = "/subscriptions/00000000-0000-0000-0000-000000000000/providers/Microsoft.Chaos/locations/eastus/targetTypes"

	p := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{ChaosStudio: p.ChaosStudio}))
	t.Cleanup(ts.Close)

	for path, want := range map[string]struct {
		status int
		body   string
	}{
		base:                         {http.StatusOK, `"name":"Microsoft-VirtualMachine"`},
		base + "/Microsoft-KeyVault": {http.StatusOK, `"displayName":"Key Vault"`},
		base + "/Microsoft-Nothing":  {http.StatusNotFound, "ResourceNotFound"},
	} {
		res, err := ts.Client().Get(ts.URL + path + "?api-version=2024-01-01")
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}

		body, err := io.ReadAll(res.Body)
		if closeErr := res.Body.Close(); err != nil || closeErr != nil {
			t.Fatalf("read %s: %v %v", path, err, closeErr)
		}

		if res.StatusCode != want.status || !strings.Contains(string(body), want.body) {
			t.Errorf("GET %s: %d %s", path, res.StatusCode, body)
		}
	}
}
