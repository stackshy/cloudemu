package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// countingTokens counts the tokens the authenticate stage verifies.
type countingTokens struct {
	iamdriver.AzureTokens
	verified int
}

func (c *countingTokens) VerifyToken(token, ownHost string) (iamdriver.AzureTokenPrincipal, error) {
	c.verified++

	return c.AzureTokens.VerifyToken(token, ownHost)
}

// TestTagsWriteIsOneOperation tags a virtual network through the Tags API with
// authentication on. The write the handler sends to the network runs as the
// caller of the tags call: its token is verified once, and the Activity Log
// holds one event for the call.
func TestTagsWriteIsOneOperation(t *testing.T) {
	const (
		group = "/subscriptions/s1/resourceGroups/rg1"
		vnet  = group + "/providers/Microsoft.Network/virtualNetworks/v1"
	)

	d := DriversFrom(azureprovider.New(config.WithAzureSubscriptions("s1")))
	d.EnforceAuth = true
	tokens := &countingTokens{AzureTokens: realTokens()}
	d.Tokens = tokens

	srv := New(d)
	token := emulatorToken(t, srv, "localhost")

	call := func(method, target, body string) string {
		t.Helper()

		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code >= http.StatusBadRequest {
			t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body.String())
		}

		return rec.Body.String()
	}

	call(http.MethodPut, group+"?api-version=2021-04-01", `{"location":"eastus"}`)
	call(http.MethodPut, vnet+"?api-version=2023-09-01",
		`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`)

	before := tokens.verified

	call(http.MethodPatch, vnet+"/providers/Microsoft.Resources/tags/default?api-version=2021-04-01",
		`{"operation":"Merge","properties":{"tags":{"env":"dev"}}}`)

	if got := tokens.verified - before; got != 1 {
		t.Errorf("the tags write verified %d tokens, want 1", got)
	}

	if got := call(http.MethodGet, vnet+"?api-version=2023-09-01", ""); !strings.Contains(got, `"env":"dev"`) {
		t.Errorf("the network does not carry the tag: %s", got)
	}

	log := call(http.MethodGet, "/subscriptions/s1/providers/Microsoft.Insights/eventtypes/management/values?api-version=2015-04-01", "")

	// One event for the create, one for the tags call, which is named after the
	// resource it is on.
	const event = `"operationName":{"localizedValue":"Microsoft.Network/virtualNetworks/write"`
	if got := strings.Count(log, event); got != 2 {
		t.Errorf("the Activity Log holds %d writes of the network, want 2: %s", got, log)
	}
}
