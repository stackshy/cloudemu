package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/rpregistration"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

func TestVersionAdmitter(t *testing.T) {
	admitter := newVersionAdmitter(rpregistration.New())

	request := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer t")

		return r
	}

	const sub = "/subscriptions/s"

	const net = sub + "/resourcegroups/rg/providers/Microsoft.Network/virtualNetworks/v"

	resources := &server.Route{Service: "Microsoft.Resources", APIVersion: server.APIVersionDated}
	network := &server.Route{Service: "Microsoft.Network", APIVersion: server.APIVersionDated}
	datedOptional := &server.Route{Service: "Microsoft.Synapse", APIVersion: server.APIVersionDatedOptional}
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
		{sub + "/resourcegroups/rg?api-version=2015-11-01-preview", resources, "NoRegisteredProviderFound"},
		{sub + "/resourcegroups/rg?api-version=1999-01-01", resources, "InvalidApiVersionParameter"},
		{sub + "/resourcegroups/rg?api-version=2999-01-01", resources, ""}, // newer than any known
		{sub + "/resourcegroups/rg?api-version=latest", resources, "InvalidApiVersionParameter"},
		{sub + "/operationresults/rg1", resources, "MissingApiVersionParameter"},
		{net, network, "MissingApiVersionParameter"},
		{net + "?api-version=2022-01-01", network, ""},
		{net + "?api-version=2022-01-02", network, "NoRegisteredProviderFound"},
		{net + "?api-version=2099-01-01", network, ""}, // a newer version than any known is accepted
		{net + "?api-version=2015-05-01-Preview", network, ""},
		{net + "?api-version=2014-07-31-Preview", network, "NoRegisteredProviderFound"},
		{net + "?api-version=1999-01-01", network, "InvalidApiVersionParameter"},
		{net + "?api-version=2022-13-01", network, "InvalidApiVersionParameter"},
		{net + "?api-version=2022-01-01-final", network, "InvalidApiVersionParameter"},
		// No route: the ARM roots need a version, any other path does not.
		{sub + "/frobs", nil, "MissingApiVersionParameter"},
		{"/Providers/Microsoft.Frob/operations", nil, "MissingApiVersionParameter"},
		{"//tenants/t/frobs", nil, "MissingApiVersionParameter"},
		{"/providers/Microsoft.Frob/operations?api-version=2023-01-01", nil, "InvalidResourceNamespace"},
		{"/providers/Microsoft.Synapse/operations", datedOptional, ""},
		{"/providers/Microsoft.Synapse/operations?api-version=", datedOptional, ""},
		{"/providers/Microsoft.Synapse/operations?api-version=2021-06-01", datedOptional, ""},
		{"/providers/Microsoft.Synapse/operations?api-version=latest", datedOptional, "InvalidApiVersionParameter"},
		{"/providers/Microsoft.Synapse/operations", nil, "MissingApiVersionParameter"},
		{sub + "/providers/Microsoft.Synapse/operations", nil, "MissingApiVersionParameter"},
		{"/providers/Microsoft.Synapse/operations/abc", nil, "MissingApiVersionParameter"},
		{sub + "/resourcegroups/rg/providers/Microsoft.Network/frobs/f?api-version=2022-01-01", nil, "InvalidResourceType"},
		{sub + "/resourcegroups/rg/providers/Microsoft.Quantum/workspaces/w?api-version=2025-12-15-preview", nil, ""}, // 501 later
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

		status := http.StatusBadRequest
		if strings.HasPrefix(c.code, "InvalidResource") {
			status = http.StatusNotFound
		}

		if err == nil || rec.Code != status || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("%s: err=%v status=%d body=%s, want %d %s", c.path, err, rec.Code, rec.Body.String(), status, c.code)
		}
	}
}

// TestVersionAdmitterChallengeFirst: a vault answers a caller without a token
// with the bearer challenge, whatever the version.
func TestVersionAdmitterChallengeFirst(t *testing.T) {
	call := &server.Call{Route: &server.Route{Service: "Microsoft.KeyVault", APIVersion: server.APIVersionPresent}}
	if err := newVersionAdmitter(nil).Admit(httptest.NewRequest(http.MethodGet, "/v/secrets/s", nil), call); err != nil {
		t.Errorf("no token: %v, want pass", err)
	}
}

// TestAdmitWithoutCatalog: a server made without the registration provider
// checks the form of a version only.
func TestAdmitWithoutCatalog(t *testing.T) {
	const path = "/subscriptions/s/resourcegroups/rg?api-version="

	call := &server.Call{Route: &server.Route{Service: "Microsoft.Resources", APIVersion: server.APIVersionDated}}

	for version, code := range map[string]string{"2015-11-02": "", "latest": azurearm.ReasonInvalidAPIVersion} {
		err := newVersionAdmitter(nil).Admit(httptest.NewRequest(http.MethodGet, path+version, http.NoBody), call)
		if cerrors.ReasonOf(err) != code {
			t.Errorf("%s: %v, want %q", version, err, code)
		}
	}
}

func TestTypeOfPath(t *testing.T) {
	const sub = "/subscriptions/s"

	for path, want := range map[string]string{
		"/subscriptions":                      "Microsoft.Resources subscriptions",
		"/tenants":                            "Microsoft.Resources tenants",
		"/providers":                          "Microsoft.Resources providers",
		"/providers/Microsoft.Sql":            "Microsoft.Resources providers",
		"/providers/Microsoft.Sql/operations": "Microsoft.Sql operations",
		sub:                                   "Microsoft.Resources subscriptions",
		sub + "/locations":                    "Microsoft.Resources subscriptions/locations",
		sub + "/resourceGroups":               "Microsoft.Resources resourceGroups",
		sub + "/resourcegroups/rg/exportTemplate":                                                  "Microsoft.Resources resourceGroups",
		sub + "/resourceGroups/rg/moveResources":                                                   "Microsoft.Resources ",
		sub + "/resourceGroups/rg/validateMoveResources":                                           "Microsoft.Resources ",
		sub + "/resourceGroups/moveResources":                                                      "Microsoft.Resources resourceGroups",
		sub + "/providers":                                                                         "Microsoft.Resources subscriptions/providers",
		sub + "/providers/Microsoft.Sql/register":                                                  "Microsoft.Resources providers",
		sub + "/providers/Microsoft.Compute/skus":                                                  "Microsoft.Compute skus",
		sub + "/resourceGroups/providers/resources":                                                "Microsoft.Resources resourceGroups",
		sub + "/providers/Microsoft.Features/providers/Microsoft.Sql/features":                     "Microsoft.Features features",
		sub + "/resourceGroups/rg/providers/Microsoft.Sql/servers/providers/databases/d":           "Microsoft.Sql servers/databases",
		sub + "/resourceGroups/rg/providers/Microsoft.Sql/servers/s/providers/Microsoft.X/locks/l": "Microsoft.X locks",
		sub + "/resourceGroups/rg/providers/Microsoft.Authorization/locks/l":                       "Microsoft.Authorization locks",
	} {
		if namespace, typ := typeOfPath(path); namespace+" "+typ != want {
			t.Errorf("%s: %s %s, want %s", path, namespace, typ, want)
		}
	}
}

// TestCatalogCoversRouteTypes: each namespace and type of a declared ARM route
// is in the catalog, so the admit stage refuses no request a handler serves and
// the providers API lists every namespace cloudemu serves.
func TestCatalogCoversRouteTypes(t *testing.T) {
	catalog := rpregistration.New()
	_, _, hs := goldenAssemble(t)
	seen := 0

	for _, h := range hs {
		for _, route := range h.Routes() {
			arm := route.Match.ARM
			if arm == nil {
				continue
			}

			seen++

			typ := arm.Type
			if typ == "" {
				typ = "operations"
			}

			if err := catalog.CheckAPIVersion(arm.Namespace, typ, "2099-01-01"); err != nil {
				t.Errorf("%T: %s/%s: %v", h, arm.Namespace, arm.Type, err)
			}
		}
	}

	if seen == 0 {
		t.Fatal("no ARM route checked")
	}
}
