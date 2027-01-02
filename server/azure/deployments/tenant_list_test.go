package deployments_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func TestWireTenantDeploymentList(t *testing.T) {
	p := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{ARMDeployments: p.ARMDeployments}))
	t.Cleanup(ts.Close)

	res, err := ts.Client().Get(ts.URL + "/providers/Microsoft.Resources/deployments?api-version=2024-03-01")
	if err != nil {
		t.Fatal(err)
	}

	body, err := io.ReadAll(res.Body)
	if closeErr := res.Body.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}

	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"value":[]`) {
		t.Fatalf("tenant deployments: %d %s", res.StatusCode, body)
	}
}
