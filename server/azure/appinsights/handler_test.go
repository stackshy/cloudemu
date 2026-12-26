package appinsights_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestCreationDateFollowsClock: a component's CreationDate and an API key's
// createdDate come from the server clock, and a later replace keeps the
// component's create time.
func TestCreationDateFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2023, 8, 9, 10, 11, 12, 0, time.UTC))
	cloudP := cloudemu.NewAzure(config.WithClock(fc))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{SubscriptionID: subID, Clock: fc, AppInsights: cloudP.AppInsights}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, "rg-ai")

	url := componentURL(ts, "rg-ai", "clock-app")
	body := map[string]any{"location": "eastus", "kind": "web", "properties": map[string]any{"Application_Type": "web"}}

	created, code := do(t, ts, http.MethodPut, url, body)
	if code != http.StatusOK {
		t.Fatalf("PUT = %d", code)
	}

	const want = "2023-08-09T10:11:12+00:00"
	if got := props(t, created)["CreationDate"]; got != want {
		t.Fatalf("CreationDate = %v, want %s", got, want)
	}

	fc.Advance(time.Hour)

	replaced, _ := do(t, ts, http.MethodPut, url, body)
	if got := props(t, replaced)["CreationDate"]; got != want {
		t.Fatalf("CreationDate after replace = %v, want %s", got, want)
	}

	cid := "/subscriptions/" + subID + "/resourceGroups/rg-ai/providers/Microsoft.Insights/components/clock-app"

	key, code := do(t, ts, http.MethodPost, ts.URL+cid+"/ApiKeys?api-version=2015-05-01", map[string]any{
		"name": "k1", "linkedReadProperties": []string{cid + "/api"},
	})
	if code != http.StatusOK {
		t.Fatalf("POST key = %d %v", code, key)
	}

	if got := key["createdDate"]; got != "2023-08-09T11:11:12+00:00" {
		t.Fatalf("key createdDate = %v", got)
	}
}
