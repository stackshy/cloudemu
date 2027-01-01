package functions_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSiteLastModifiedFollowsClock: lastModifiedTimeUtc is the provider's
// last-write time, not the time of the read.
func TestSiteLastModifiedFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2024, 7, 1, 8, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewAzure(config.WithClock(fc))
	srv := httptest.NewServer(azureserver.New(azureserver.Drivers{Functions: cloud.Functions}))
	t.Cleanup(srv.Close)

	ensureRG(t, http.DefaultClient, srv.URL, subID, rgName)

	put := doRequest(t, srv, http.MethodPut, sitesURL("clock")+apiVer, `{"kind":"functionapp","location":"westus"}`)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("PUT status = %d; body=%s", put.StatusCode, readBody(t, put))
	}

	_ = put.Body.Close()

	fc.Advance(time.Hour)

	got := readBody(t, doRequest(t, srv, http.MethodGet, sitesURL("clock")+apiVer, ""))
	if !strings.Contains(got, `"lastModifiedTimeUtc":"2024-07-01T08:00:00Z"`) {
		t.Fatalf("GET body lacks the provider write time: %s", got)
	}
}
