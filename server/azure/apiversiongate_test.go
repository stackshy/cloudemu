package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

func TestAPIVersionGate(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC))
	gate := newAPIVersionGate(clock, unrouted)

	const sub = "/subscriptions/s"

	cases := []struct {
		path string
		code string // "" when the request passes
	}{
		{sub + "/resourcegroups/rg", "MissingApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=2021-04-01", ""},
		{sub + "/resourcegroups/rg?api-version=2015-11-01-preview", ""},
		{sub + "/resourcegroups/rg?api-version=1999-01-01", "InvalidApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=2999-01-01", "InvalidApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=latest", "InvalidApiVersionParameter"},
		{sub + "/resourcegroups", "MissingApiVersionParameter"},
		{sub + "/resources", "MissingApiVersionParameter"},
		{sub + "/tagNames", "MissingApiVersionParameter"},
		{sub + "/providers", "MissingApiVersionParameter"},
		{sub + "/providers/Microsoft.Storage/register", "MissingApiVersionParameter"},
		{sub + "/resourcegroups/rg/resources", "MissingApiVersionParameter"},
		{sub + "/resourcegroups/rg/providers/Microsoft.Resources/deployments/d", "MissingApiVersionParameter"},
		{sub + "/resourcegroups/rg/providers/Microsoft.Authorization/locks/l", "MissingApiVersionParameter"},
		{sub + "/providers/Microsoft.Resources/tags/default", "MissingApiVersionParameter"},
		// Out of scope: other resource types, poll URLs and data planes.
		{sub + "/resourcegroups/rg/providers/Microsoft.Network/virtualNetworks/v", ""},
		{sub + "/providers/Microsoft.Insights/activityLogs", ""},
		{sub + "/operationresults/rg1", ""},
		{sub + "/resourcegroups/rg/providers/Microsoft.Resources/deployments/d/operationStatuses/op", ""},
		{"/container/blob", ""},
	}

	for _, c := range cases {
		rec := httptest.NewRecorder()
		_, pass := gate(rec, httptest.NewRequest(http.MethodGet, c.path, nil))

		if c.code == "" {
			if !pass {
				t.Errorf("%s: blocked with %s, want pass", c.path, rec.Body.String())
			}

			continue
		}

		if pass || rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("%s: pass=%v status=%d body=%s, want 400 %s", c.path, pass, rec.Code, rec.Body.String(), c.code)
		}
	}
}
