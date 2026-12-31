package virtualmachines_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestVMPATCHRefusesAdminUserAndComputerNameChange checks AZ-006: those two
// osProfile values are fixed at create. A PATCH that changes either one
// returns 409 PropertyChangeNotAllowed and GET keeps the original values. A
// PATCH that resends the same values still succeeds.
func TestVMPATCHRefusesAdminUserAndComputerNameChange(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	client := newSDKClient(t, ts)
	ctx := context.Background()
	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "vm1", armcompute.VirtualMachine{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.VirtualMachineProperties{
			StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{
				Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"),
				SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest"),
			}},
			NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{
				ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/fixture-nic"),
			}}},
			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3)},
			OSProfile:       &armcompute.OSProfile{ComputerName: to.Ptr("one"), AdminUsername: to.Ptr("azureuser")},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := pollUntilDone(ctx, poller); err != nil {
		t.Fatalf("create poll: %v", err)
	}

	same := patchVM(t, ts, `{"properties":{"osProfile":{"adminUsername":"azureuser","computerName":"one"}}}`)
	if same != http.StatusOK {
		t.Fatalf("PATCH with the same osProfile: status %d, want 200", same)
	}

	changed := patchVM(t, ts, `{"properties":{"osProfile":{"adminUsername":"other","computerName":"two"}}}`)
	if changed != http.StatusConflict {
		t.Fatalf("PATCH with a new admin user and computer name: status %d, want 409", changed)
	}

	got, err := client.Get(ctx, "rg-1", "vm1", nil)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Properties == nil || got.Properties.OSProfile == nil {
		t.Fatal("GET lost osProfile")
	}
	if got.Properties.OSProfile.ComputerName == nil || *got.Properties.OSProfile.ComputerName != "one" {
		t.Errorf("computerName=%v, want one", got.Properties.OSProfile.ComputerName)
	}
	if got.Properties.OSProfile.AdminUsername == nil || *got.Properties.OSProfile.AdminUsername != "azureuser" {
		t.Errorf("adminUsername=%v, want azureuser", got.Properties.OSProfile.AdminUsername)
	}
}

func patchVM(t *testing.T, ts *httptest.Server, body string) int {
	t.Helper()

	url := ts.URL + "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm1?api-version=2023-09-01"
	req, err := http.NewRequest(http.MethodPatch, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == http.StatusConflict && !strings.Contains(string(raw), "PropertyChangeNotAllowed") {
		t.Errorf("409 body missing PropertyChangeNotAllowed: %s", raw)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
		var envelope map[string]any
		_ = json.Unmarshal(raw, &envelope)
		t.Fatalf("PATCH status %d body %s", resp.StatusCode, raw)
	}

	return resp.StatusCode
}
