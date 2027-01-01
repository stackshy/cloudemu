package azure_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// Flexible servers and Cosmos DB for PostgreSQL share one checkNameAvailability
// path; the type in the body chooses the service.
func TestSharedPostgresNameCheck(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{
		PostgresFlex: cloudP.PostgresFlex, CosmosPostgreSQL: cloudP.CosmosPostgreSQL,
	}))
	t.Cleanup(ts.Close)

	url := ts.URL + "/subscriptions/sub-1/providers/Microsoft.DBforPostgreSQL/checkNameAvailability?api-version=2024-08-01"

	for body, want := range map[string]string{
		`{"name":"Bad_Name","type":"Microsoft.DBforPostgreSQL/flexibleServers"}`: `"reason":"Invalid"`,
		`{"name":"free-name","type":"Microsoft.DBforPostgreSQL/serverGroupsv2"}`: `"nameAvailable":true`,
	} {
		resp, err := http.Post(url, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(got), want) {
			t.Errorf("%s = %d %s, %v; want %s", body, resp.StatusCode, got, err, want)
		}
	}
}
