package virtualmachines_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// TestVMWithoutLocation: a VM created without a location reports the default
// region, and the resource inventory shows it in the region of the emulator.
func TestVMWithoutLocation(t *testing.T) {
	cloud := cloudemu.NewAzure(config.WithRegion("westeurope"))

	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{VirtualMachines: cloud.VirtualMachines, Network: cloud.VNet}))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")
	putNIC(t, ts, validNICID)

	props := `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage +
		`,"osProfile":` + validOSProf + `,"networkProfile":` + validNIC + `}`

	for _, call := range []struct{ method, body string }{{http.MethodPut, `{"properties":` + props + `}`}, {http.MethodGet, ""}} {
		req, err := http.NewRequest(call.method, ts.URL+armBasePath("vm-nowhere")+apiVersion, strings.NewReader(call.body))
		if err != nil {
			t.Fatal(err)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		var vm struct{ Location string }

		err = json.NewDecoder(resp.Body).Decode(&vm)
		resp.Body.Close()

		if err != nil || vm.Location != "eastus" {
			t.Errorf("%s: %s, location %q (%v), want eastus", call.method, resp.Status, vm.Location, err)
		}
	}

	found, err := cloud.ResourceDiscovery.List(t.Context(), resourcediscovery.Query{})
	if err != nil {
		t.Fatal(err)
	}

	for i := range found {
		if found[i].Type == resourcediscovery.TypeInstance && found[i].Region == "westeurope" {
			return
		}
	}

	t.Errorf("no VM in westeurope in the inventory: %+v", found)
}
