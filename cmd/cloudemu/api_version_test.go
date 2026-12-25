//go:build unix

package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeAPIVersion holds the Azure api-version rows.
func TestServeAPIVersion(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "azure/api-version/resources-missing", Run: azureResourcesMissingAPIVersion},
		{Name: "azure/api-version/newer-vnet", Run: azureNewerVNetAPIVersion},
	})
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
