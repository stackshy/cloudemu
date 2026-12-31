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
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestVMPATCHRefusesAdminUserAndComputerNameChange checks AZ-006: those two
// osProfile values are fixed at create. A PATCH that changes either one,
// including an explicit empty string, returns 409 PropertyChangeNotAllowed
// and GET keeps the original values. A PATCH that resends the same values,
// or omits them, still succeeds.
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

	omitted := patchVM(t, ts, `{"properties":{"hardwareProfile":{"vmSize":"Standard_D2s_v3"}}}`)
	if omitted != http.StatusOK {
		t.Fatalf("PATCH that omits osProfile: status %d, want 200", omitted)
	}

	changedUser := patchVM(t, ts, `{"properties":{"osProfile":{"adminUsername":"other"}}}`)
	if changedUser != http.StatusConflict {
		t.Fatalf("PATCH with a new admin user: status %d, want 409", changedUser)
	}
	assertOSProfile(t, client, "one", "azureuser")

	changedName := patchVM(t, ts, `{"properties":{"osProfile":{"computerName":"two"}}}`)
	if changedName != http.StatusConflict {
		t.Fatalf("PATCH with a new computer name: status %d, want 409", changedName)
	}
	assertOSProfile(t, client, "one", "azureuser")

	emptyUser := patchVM(t, ts, `{"properties":{"osProfile":{"adminUsername":""}}}`)
	if emptyUser != http.StatusConflict {
		t.Fatalf("PATCH with an empty admin user: status %d, want 409", emptyUser)
	}
	assertOSProfile(t, client, "one", "azureuser")

	emptyName := patchVM(t, ts, `{"properties":{"osProfile":{"computerName":""}}}`)
	if emptyName != http.StatusConflict {
		t.Fatalf("PATCH with an empty computer name: status %d, want 409", emptyName)
	}
	assertOSProfile(t, client, "one", "azureuser")

	cased := patchVM(t, ts, `{"properties":{"osProfile":{"ComputerName":"two"}}}`)
	if cased != http.StatusConflict {
		t.Fatalf("PATCH with an alternate-cased computer name: status %d, want 409", cased)
	}
	assertOSProfile(t, client, "one", "azureuser")

	// encoding/json keeps the last osProfile object. A later object that omits
	// the name must not hide a changed name in the earlier one.
	repeated := patchVM(t, ts, `{"properties":{"osProfile":{"computerName":"two"},"OSProfile":{"customData":"eA=="}}}`)
	if repeated != http.StatusConflict {
		t.Fatalf("PATCH with a changed name in an earlier osProfile: status %d, want 409", repeated)
	}
	assertOSProfile(t, client, "one", "azureuser")

	// The decoder keeps the last spelling. The other spelling still changed the name.
	conflict, conflictBody := patchVMBody(t, ts, `{"properties":{"osProfile":{"computerName":"two","ComputerName":"one"}}}`)
	if conflict != http.StatusBadRequest {
		t.Fatalf("PATCH with two spellings of computerName: status %d body %s, want 400", conflict, conflictBody)
	}
	assertOSProfile(t, client, "one", "azureuser")

	agree := patchVM(t, ts, `{"properties":{"osProfile":{"computerName":"one","ComputerName":"one"}}}`)
	if agree != http.StatusOK {
		t.Fatalf("PATCH with two spellings of the same computer name: status %d, want 200", agree)
	}
	assertOSProfile(t, client, "one", "azureuser")

	// encoding/json keeps the last properties object. A later object that omits
	// osProfile must not hide a changed name in the earlier one.
	hiddenName := patchVM(t, ts, `{"properties":{"osProfile":{"computerName":"two"}},"Properties":{"hardwareProfile":{"vmSize":"Standard_D2s_v3"}}}`)
	if hiddenName != http.StatusConflict {
		t.Fatalf("PATCH with a changed name in an earlier properties object: status %d, want 409", hiddenName)
	}
	assertOSProfile(t, client, "one", "azureuser")

	hiddenUser := patchVM(t, ts, `{"properties":{"osProfile":{"adminUsername":"other"}},"Properties":{"hardwareProfile":{"vmSize":"Standard_D2s_v3"}}}`)
	if hiddenUser != http.StatusConflict {
		t.Fatalf("PATCH with a changed admin user in an earlier properties object: status %d, want 409", hiddenUser)
	}
	assertOSProfile(t, client, "one", "azureuser")
}

func assertOSProfile(t *testing.T, client *armcompute.VirtualMachinesClient, wantName, wantUser string) {
	t.Helper()

	got, err := client.Get(context.Background(), "rg-1", "vm1", nil)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Properties == nil || got.Properties.OSProfile == nil {
		t.Fatal("GET lost osProfile")
	}
	if got.Properties.OSProfile.ComputerName == nil || *got.Properties.OSProfile.ComputerName != wantName {
		t.Errorf("computerName=%v, want %s", got.Properties.OSProfile.ComputerName, wantName)
	}
	if got.Properties.OSProfile.AdminUsername == nil || *got.Properties.OSProfile.AdminUsername != wantUser {
		t.Errorf("adminUsername=%v, want %s", got.Properties.OSProfile.AdminUsername, wantUser)
	}
}

// TestLegacyOSProfileRecordWaitsForPATCHSuccess checks a VM restored from a
// snapshot that predates the stored osProfile names. A PATCH that fails while
// attaching a data disk must not change what GET shows, and a later PATCH of
// the create-time computer name still succeeds.
func TestLegacyOSProfileRecordWaitsForPATCHSuccess(t *testing.T) {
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

	forgetStoredOSProfile(t, cloudP.VirtualMachines.Mock)

	status, body := patchVMBody(t, ts, `{"properties":{"osProfile":{"computerName":"two"},"storageProfile":{"dataDisks":[{"lun":0,"createOption":"Attach"}]}}}`)
	if status != http.StatusBadRequest {
		t.Fatalf("PATCH with a bad data disk: status %d body %s, want 400", status, body)
	}
	assertOSProfile(t, client, "one", "azureuser")

	same := patchVM(t, ts, `{"properties":{"osProfile":{"computerName":"one"}}}`)
	if same != http.StatusOK {
		t.Fatalf("PATCH resending the create-time computer name: status %d, want 200", same)
	}
	assertOSProfile(t, client, "one", "azureuser")
}

func forgetStoredOSProfile(t *testing.T, mock interface {
	Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error)
	Restore(context.Context, snapshot.Segment) error
}) {
	t.Helper()

	ctx := context.Background()
	frozen, err := mock.Snapshot(ctx, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	seg, err := snapshot.Encode(ctx, frozen, snapshot.BodyTable{})
	if err != nil {
		t.Fatal(err)
	}

	var raw map[string]any
	if err := json.Unmarshal(seg.State, &raw); err != nil {
		t.Fatal(err)
	}
	instances, _ := raw["instances"].(map[string]any)
	for _, item := range instances {
		inst, _ := item.(map[string]any)
		delete(inst, "computerName")
		delete(inst, "adminUsername")
	}
	cleared, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.Restore(ctx, snapshot.Segment{State: cleared}); err != nil {
		t.Fatal(err)
	}
}

func patchVMBody(t *testing.T, ts *httptest.Server, body string) (int, string) {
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

	return resp.StatusCode, string(raw)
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
