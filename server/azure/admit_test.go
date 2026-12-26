package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

func TestVersionAdmitter(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC))
	admitter := newVersionAdmitter(clock)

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
		err := admitter.Admit(httptest.NewRequest(http.MethodGet, c.path, nil), &server.Call{})

		if c.code == "" {
			if err != nil {
				t.Errorf("%s: %v, want pass", c.path, err)
			}

			continue
		}

		rec := httptest.NewRecorder()
		azurearm.ARM.WriteError(rec, httptest.NewRequest(http.MethodGet, c.path, nil), err)

		if err == nil || rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("%s: err=%v status=%d body=%s, want 400 %s", c.path, err, rec.Code, rec.Body.String(), c.code)
		}
	}
}
