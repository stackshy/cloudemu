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

	request := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer t")

		return r
	}

	const sub = "/subscriptions/s"

	const net = sub + "/resourcegroups/rg/providers/Microsoft.Network/virtualNetworks/v"

	resources := &server.Route{Service: "Microsoft.Resources", APIVersion: server.APIVersionDated}
	network := &server.Route{Service: "Microsoft.Network", APIVersion: server.APIVersionDated}
	vault := &server.Route{Service: "Microsoft.KeyVault", APIVersion: server.APIVersionPresent}
	blob := &server.Route{Service: "Microsoft.Storage"}

	cases := []struct {
		path  string
		route *server.Route
		code  string // "" when the request passes
	}{
		{sub + "/resourcegroups/rg", resources, "MissingApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=", resources, "MissingApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=2021-04-01", resources, ""},
		{sub + "/resourcegroups/rg?api-version=2015-11-01-preview", resources, ""},
		{sub + "/resourcegroups/rg?api-version=1999-01-01", resources, "InvalidApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=2999-01-01", resources, "InvalidApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=latest", resources, "InvalidApiVersionParameter"},
		{sub + "/operationresults/rg1", resources, "MissingApiVersionParameter"},
		{net, network, "MissingApiVersionParameter"},
		{net + "?api-version=2022-01-01", network, ""},
		{net + "?api-version=2099-01-01", network, ""}, // a newer version than any known is accepted
		{net + "?api-version=2014-07-31-Preview", network, ""},
		{net + "?api-version=1999-01-01", network, "InvalidApiVersionParameter"},
		{net + "?api-version=2022-13-01", network, "InvalidApiVersionParameter"},
		{net + "?api-version=2022-01-01-final", network, "InvalidApiVersionParameter"},
		// No route: the ARM roots need a version, any other path does not.
		{sub + "/frobs", nil, "MissingApiVersionParameter"},
		{"/Providers/Microsoft.Frob/operations", nil, "MissingApiVersionParameter"},
		{"//tenants/t/frobs", nil, "MissingApiVersionParameter"},
		{"/providers/Microsoft.Frob/operations?api-version=2023-01-01", nil, ""},
		{"/frobs", nil, ""},
		// Data planes: a vault takes any version once the caller has a token.
		{"/v/secrets/s", vault, "api-version must be specified"},
		{"/v/secrets/s?api-version=7.4", vault, ""},
		{"/container/blob", blob, ""},
		{"/subscriptions/blob", blob, ""},
	}

	for _, c := range cases {
		err := admitter.Admit(request(c.path), &server.Call{Route: c.route})

		if c.code == "" {
			if err != nil {
				t.Errorf("%s: %v, want pass", c.path, err)
			}

			continue
		}

		rec := httptest.NewRecorder()
		azurearm.ARM.WriteError(rec, request(c.path), err)

		if err == nil || rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("%s: err=%v status=%d body=%s, want 400 %s", c.path, err, rec.Code, rec.Body.String(), c.code)
		}
	}
}

// TestVersionAdmitterChallengeFirst: a vault answers a caller without a token
// with the bearer challenge, whatever the version.
func TestVersionAdmitterChallengeFirst(t *testing.T) {
	call := &server.Call{Route: &server.Route{Service: "Microsoft.KeyVault", APIVersion: server.APIVersionPresent}}
	if err := newVersionAdmitter(config.RealClock{}).Admit(httptest.NewRequest(http.MethodGet, "/v/secrets/s", nil), call); err != nil {
		t.Errorf("no token: %v, want pass", err)
	}
}
