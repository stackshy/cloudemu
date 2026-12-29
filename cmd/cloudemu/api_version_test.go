//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// How long a test waits for a line in the log of serve, and how often it looks.
const (
	logWait = 10 * time.Second
	logPoll = 50 * time.Millisecond
)

// TestServeAPIVersion holds the Azure api-version rows.
func TestServeAPIVersion(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "azure/api-version/missing", Run: azureStorageAccountMissingAPIVersion},
		{Name: "azure/api-version/too-old", Run: azureTooOldVNetAPIVersion},
		{Name: "azure/api-version/resources-missing", Run: azureResourcesMissingAPIVersion},
		{Name: "azure/api-version/newer-vnet", Run: azureNewerVNetAPIVersion},
		{Name: "azure/api-version/resources-newer", Run: azureNewerResourcesAPIVersion},
		{Name: "azure/api-version/never-existed", Run: azureNeverExistedAPIVersion},
		{Name: "azure/api-version/provider-lists-real-versions", Run: azureProviderListsRealVersions},
		{Name: "azure/api-version/eventhub-provider", Run: azureEventHubProvider},
		{Name: "azure/operations/api-version-location", Run: azurePollURLsCarryAPIVersion},
	})
}

// azureStorageAccountMissingAPIVersion is G41: a storage account PUT without
// api-version answers 400 MissingApiVersionParameter.
func azureStorageAccountMissingAPIVersion(t *testing.T, inst *servetest.Instance) error {
	return refusedAPIVersion(t, inst, "rg-g41", "/providers/Microsoft.Storage/storageAccounts/g41account",
		`{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`, "MissingApiVersionParameter")
}

// azureTooOldVNetAPIVersion is G42: 1999-01-01 is older than Azure Resource
// Manager, so no type ever had it.
func azureTooOldVNetAPIVersion(t *testing.T, inst *servetest.Instance) error {
	return refusedAPIVersion(t, inst, "rg-g42", "/providers/Microsoft.Network/virtualNetworks/g42-vnet?api-version=1999-01-01",
		`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.61.0.0/16"]}}}`, "InvalidApiVersionParameter")
}

// refusedAPIVersion PUTs body to resource, a path and query under the resource
// group rg, and wants a 400 with the error code.
func refusedAPIVersion(t *testing.T, inst *servetest.Instance, rg, resource, body, code string) error {
	t.Helper()

	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	group := "/subscriptions/" + azureSub + "/resourcegroups/" + rg

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, group, "2021-04-01"), `{"location":"eastus"}`, armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("create resource group", http.StatusOK, http.StatusCreated); err != nil {
		return err
	}

	resp, err = rawCall(ctx, inst, http.MethodPut, inst.URL[servetest.Azure]+group+resource, body, armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("PUT "+resource, http.StatusBadRequest); err != nil {
		return err
	}

	if got := resp.jsonField("error.code"); got != code {
		return fmt.Errorf("%w: error.code %v, want %s", errUnexpected, got, code)
	}

	return nil
}

// azureResourcesMissingAPIVersion is G43: a Microsoft.Resources request
// without api-version answers 400 MissingApiVersionParameter.
func azureResourcesMissingAPIVersion(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	resp, err := rawCall(ctx, inst, http.MethodPut, inst.URL[servetest.Azure]+"/subscriptions/"+azureSub+"/resourcegroups/rg-g43",
		`{"location":"eastus"}`, armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("resource group PUT without api-version", http.StatusBadRequest); err != nil {
		return err
	}

	if code := resp.jsonField("error.code"); code != "MissingApiVersionParameter" {
		return fmt.Errorf("%w: error.code %v, want MissingApiVersionParameter", errUnexpected, code)
	}

	return nil
}

// azureNewerVNetAPIVersion is G42c: a VNet PUT with an api-version newer than
// any the catalog knows is accepted.
func azureNewerVNetAPIVersion(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	rg := "/subscriptions/" + azureSub + "/resourcegroups/rg-g42c"

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, rg, "2021-04-01"), `{"location":"eastus"}`, armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("create resource group", http.StatusOK, http.StatusCreated); err != nil {
		return err
	}

	resp, err = rawCall(ctx, inst, http.MethodPut,
		armURL(inst, rg+"/providers/Microsoft.Network/virtualNetworks/g42c-vnet", "2099-01-01"),
		`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.60.0.0/16"]}}}`, armHeaders())
	if err != nil {
		return err
	}

	return resp.want("VNet PUT with api-version 2099-01-01", http.StatusOK, http.StatusCreated)
}

// azureNewerResourcesAPIVersion is G43b: a resource group PUT with a version
// newer than any known one is served, and logged once.
func azureNewerResourcesAPIVersion(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	const version = "2099-01-01"

	for range 2 {
		resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, "/subscriptions/"+azureSub+"/resourcegroups/rg-g43b", version),
			`{"location":"eastus"}`, armHeaders())
		if err != nil {
			return err
		}

		if err := resp.want("resource group PUT with api-version "+version, http.StatusOK, http.StatusCreated); err != nil {
			return err
		}
	}

	// The log of a container arrives a moment after the answer.
	n := 0
	for end := time.Now().Add(logWait); n == 0 && time.Now().Before(end); time.Sleep(logPoll) {
		n = strings.Count(inst.Log(), "api-version="+version)
	}

	if n = strings.Count(inst.Log(), "api-version="+version); n != 1 {
		return fmt.Errorf("%w: %d log lines name api-version %s, want 1", errUnexpected, n, version)
	}

	return nil
}

// azureNeverExistedAPIVersion: ARM refuses a version its resource type never
// had, although other types of the namespace may have it.
func azureNeverExistedAPIVersion(t *testing.T, inst *servetest.Instance) error {
	return refusedAPIVersion(t, inst, "rg-never", "/providers/Microsoft.Network/virtualNetworks/never-vnet?api-version=2021-04-02",
		`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.62.0.0/16"]}}}`, "NoRegisteredProviderFound")
}

// azureProviderListsRealVersions: the providers API lists the versions a type
// really has, the newest first.
func azureProviderListsRealVersions(t *testing.T, inst *servetest.Instance) error {
	versions, err := providerVersions(t, inst, "Microsoft.Network")
	if err != nil {
		return err
	}

	got := versions["virtualNetworks"]
	if !slices.Contains(got, "2023-09-01") || !slices.Contains(got, "2015-06-15") || slices.Contains(got, "2021-04-01") {
		return fmt.Errorf("%w: api-versions of virtualNetworks: %v", errUnexpected, got)
	}

	if !slices.IsSortedFunc(got, func(a, b string) int { return strings.Compare(b, a) }) {
		return fmt.Errorf("%w: api-versions of virtualNetworks are not newest first: %v", errUnexpected, got)
	}

	return nil
}

// azureEventHubProvider: every namespace cloudemu serves is listed with its
// types. The Azure CLI reads the api-version of "az resource show" from there.
func azureEventHubProvider(t *testing.T, inst *servetest.Instance) error {
	versions, err := providerVersions(t, inst, "Microsoft.EventHub")
	if err != nil {
		return err
	}

	for _, typ := range []string{"namespaces", "namespaces/eventhubs", "namespaces/eventhubs/consumergroups"} {
		if !slices.Contains(versions[typ], "2024-01-01") {
			return fmt.Errorf("%w: api-versions of %s: %v", errUnexpected, typ, versions[typ])
		}
	}

	return nil
}

// providerVersions reads the api-versions of the types of a resource provider.
func providerVersions(t *testing.T, inst *servetest.Instance, namespace string) (map[string][]string, error) {
	t.Helper()

	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return nil, err
	}

	resp, err := rawCall(ctx, inst, http.MethodGet, armURL(inst, "/subscriptions/"+azureSub+"/providers/"+namespace, "2021-04-01"),
		"", armHeaders())
	if err != nil {
		return nil, err
	}

	if err := resp.want("GET "+namespace, http.StatusOK); err != nil {
		return nil, err
	}

	var body struct {
		Namespace         string `json:"namespace"`
		RegistrationState string `json:"registrationState"`
		ResourceTypes     []struct {
			ResourceType string   `json:"resourceType"`
			APIVersions  []string `json:"apiVersions"`
		} `json:"resourceTypes"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, err
	}

	if body.Namespace != namespace || body.RegistrationState == "" {
		return nil, fmt.Errorf("%w: provider %q in state %q", errUnexpected, body.Namespace, body.RegistrationState)
	}

	versions := map[string][]string{}
	for _, rt := range body.ResourceTypes {
		versions[rt.ResourceType] = rt.APIVersions
	}

	return versions, nil
}

// azurePollURLsCarryAPIVersion: the operation URLs of a disk create and a
// resource group delete carry the api-version of the request, as ARM's do.
func azurePollURLsCarryAPIVersion(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	rg := "/subscriptions/" + azureSub + "/resourcegroups/rg-poll-version"

	for _, c := range []struct{ method, path, version, body string }{
		{http.MethodPut, rg, "2021-04-01", `{"location":"eastus"}`},
		{
			http.MethodPut, rg + "/providers/Microsoft.Compute/disks/d", "2023-04-02",
			`{"location":"eastus","properties":{"creationData":{"createOption":"Empty"},"diskSizeGB":8}}`,
		},
		{http.MethodDelete, rg, "2021-04-01", ""},
	} {
		resp, err := rawCall(ctx, inst, c.method, armURL(inst, c.path, c.version), c.body, armHeaders())
		if err != nil {
			return err
		}

		if err := resp.want(c.method+" "+c.path, http.StatusOK, http.StatusCreated, http.StatusAccepted); err != nil {
			return err
		}

		for _, name := range []string{"Azure-AsyncOperation", "Location"} {
			if v := resp.Header.Get(name); v != "" && !strings.Contains(v, "api-version="+c.version) {
				return fmt.Errorf("%w: %s %s: %s %q without api-version %s", errUnexpected, c.method, c.path, name, v, c.version)
			}
		}
	}

	return nil
}
