//go:build unix

package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeAPIVersion holds the Azure api-version rows.
func TestServeAPIVersion(t *testing.T) {
	d4 := func(symptom string) *servetest.Gap { return &servetest.Gap{Issues: []string{"D4"}, Symptom: symptom} }

	runServeRows(t, []serveRow{
		{Name: "azure/api-version/missing", Gap: d4("status 200"), Run: azureStorageAccountMissingAPIVersion},
		{Name: "azure/api-version/too-old", Gap: d4("status 201"), Run: azureTooOldVNetAPIVersion},
		{Name: "azure/api-version/resources-missing", Run: azureResourcesMissingAPIVersion},
		{Name: "azure/api-version/newer-vnet", Run: azureNewerVNetAPIVersion},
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
// any the catalog knows is accepted (owner decision 7).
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
