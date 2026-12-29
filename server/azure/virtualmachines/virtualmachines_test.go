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

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// armBasePath returns the per-test ARM resource URL for a given VM name.
func armBasePath(name string) string {
	return "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/" + name
}

const apiVersion = "?api-version=2023-09-01"

func newAzureTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	cloud := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloud.VirtualMachines, Network: cloud.VNet})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	return ts
}

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("ensureRG new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("ensureRG PUT %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

// putNIC creates a network interface through ARM.
func putNIC(t *testing.T, ts *httptest.Server, id string) {
	t.Helper()

	req, err := http.NewRequest(http.MethodPut, ts.URL+id+apiVersion,
		strings.NewReader(`{"location":"eastus","properties":{"ipConfigurations":[{"name":"ipconfig1","properties":{}}]}}`))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", id, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		dump, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT %s: status %d, body=%s", id, resp.StatusCode, dump)
	}
}

// seedNICs creates network interfaces in rg-1, for tests that attach a VM to
// one without serving Microsoft.Network.
func seedNICs(t *testing.T, network netdriver.Networking, names ...string) {
	t.Helper()

	nics, ok := network.(netdriver.AzureNetworkInterfaces)
	if !ok {
		t.Fatalf("%T has no network interfaces", network)
	}

	for _, name := range names {
		if _, err := nics.CreateOrUpdateNetworkInterface(context.Background(), "rg-1", name, netdriver.AzureNICConfig{
			Location: "eastus", IPConfigs: []netdriver.AzureIPConfig{{Name: "ipconfig1", Primary: true}},
		}); err != nil {
			t.Fatalf("seed nic %s: %v", name, err)
		}
	}
}

func putVM(t *testing.T, ts *httptest.Server, name string) map[string]any {
	t.Helper()

	nicID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/" + name + "-nic"
	putNIC(t, ts, nicID)

	body := strings.NewReader(`{
		"location": "eastus",
		"tags": {"env": "test"},
		"properties": {
			"hardwareProfile": {"vmSize": "Standard_D2s_v3"},
			"storageProfile": {
				"imageReference": {"publisher": "Canonical", "offer": "UbuntuServer", "sku": "22.04-LTS", "version": "latest"}
			},
			"osProfile": {"computerName": "` + name + `", "adminUsername": "azureuser"},
			"networkProfile": {"networkInterfaces": [{"id": "` + nicID + `"}]}
		}
	}`)

	req, err := http.NewRequest(http.MethodPut, ts.URL+armBasePath(name)+apiVersion, body)
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", name, err)
	}
	defer resp.Body.Close()

	// A create returns 201 Created (provisioningState "Creating"); an idempotent
	// re-PUT that updates in place returns 200 OK. Both are valid.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		dump, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT %s: status %d, body=%s", name, resp.StatusCode, dump)
	}

	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	return out
}

func TestVMCreateOrUpdate(t *testing.T) {
	ts := newAzureTestServer(t)
	got := putVM(t, ts, "vm-1")

	if got["name"] != "vm-1" {
		t.Errorf("name=%v want vm-1", got["name"])
	}

	wantID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm-1"
	if got["id"] != wantID {
		t.Errorf("id=%v want %s", got["id"], wantID)
	}

	if got["type"] != "Microsoft.Compute/virtualMachines" {
		t.Errorf("type=%v", got["type"])
	}

	props, _ := got["properties"].(map[string]any)
	// A create is a long-running op: the initial response reports "Creating".
	if props["provisioningState"] != "Creating" {
		t.Errorf("provisioningState=%v want Creating", props["provisioningState"])
	}

	if props["vmId"] == "" || props["vmId"] == nil {
		t.Error("expected non-empty vmId (driver instance ID)")
	}

	// A subsequent GET reports the settled "Succeeded" state.
	gotGet := getVM(t, ts, "vm-1")
	getProps, _ := gotGet["properties"].(map[string]any)

	if getProps["provisioningState"] != "Succeeded" {
		t.Errorf("GET provisioningState=%v want Succeeded", getProps["provisioningState"])
	}
}

func TestVMGet(t *testing.T) {
	ts := newAzureTestServer(t)
	_ = putVM(t, ts, "vm-get")

	resp, err := ts.Client().Get(ts.URL + armBasePath("vm-get") + apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}

	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if got["name"] != "vm-get" {
		t.Errorf("name=%v", got["name"])
	}
}

func TestVMGetNotFound(t *testing.T) {
	ts := newAzureTestServer(t)

	resp, err := ts.Client().Get(ts.URL + armBasePath("missing") + apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status=%d want 404", resp.StatusCode)
	}

	var env map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&env)

	body, _ := env["error"].(map[string]any)
	if body["code"] != "ResourceNotFound" {
		t.Errorf("code=%v want ResourceNotFound", body["code"])
	}
}

func TestVMList(t *testing.T) {
	ts := newAzureTestServer(t)
	_ = putVM(t, ts, "vm-a")
	_ = putVM(t, ts, "vm-b")

	listURL := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines"

	resp, err := ts.Client().Get(ts.URL + listURL + apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}

	var got struct {
		Value []map[string]any `json:"value"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if len(got.Value) != 2 {
		t.Errorf("got %d VMs want 2", len(got.Value))
	}

	names := map[string]bool{}
	for _, v := range got.Value {
		if n, ok := v["name"].(string); ok {
			names[n] = true
		}
	}

	if !names["vm-a"] || !names["vm-b"] {
		t.Errorf("missing vms in list: %v", names)
	}
}

func TestVMListSubscriptionScope(t *testing.T) {
	ts := newAzureTestServer(t)
	_ = putVM(t, ts, "vm-sub")

	listURL := "/subscriptions/sub-1/providers/Microsoft.Compute/virtualMachines"

	resp, err := ts.Client().Get(ts.URL + listURL + apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}

func TestVMDelete(t *testing.T) {
	ts := newAzureTestServer(t)
	_ = putVM(t, ts, "vm-del")

	req, _ := http.NewRequest(http.MethodDelete, ts.URL+armBasePath("vm-del")+apiVersion, http.NoBody)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("delete status=%d want 202", resp.StatusCode)
	}

	if resp.Header.Get("Azure-AsyncOperation") == "" {
		t.Error("missing Azure-AsyncOperation header on delete response")
	}
}

func TestVMLifecycleActions(t *testing.T) {
	ts := newAzureTestServer(t)
	_ = putVM(t, ts, "vm-life")

	for _, action := range []string{"powerOff", "start", "restart"} {
		t.Run(action, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost,
				ts.URL+armBasePath("vm-life")+"/"+action+apiVersion, http.NoBody)

			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusAccepted {
				dump, _ := io.ReadAll(resp.Body)
				t.Errorf("%s: status=%d body=%s", action, resp.StatusCode, dump)
			}

			if resp.Header.Get("Azure-AsyncOperation") == "" {
				t.Errorf("%s: missing Azure-AsyncOperation header", action)
			}
		})
	}
}

func TestVMUnsupportedMethod(t *testing.T) {
	ts := newAzureTestServer(t)

	// PATCH is now a supported operation (Update); POST directly on a named
	// VM resource (no sub-resource action) remains unsupported.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+armBasePath("x")+apiVersion, http.NoBody)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("status=%d want 501", resp.StatusCode)
	}
}

func TestVMHandlerIgnoresOtherProviders(t *testing.T) {
	// Sanity check: our handler shouldn't claim non-Compute ARM URLs. The
	// server.Server returns 501 when no handler matches.
	ts := newAzureTestServer(t)

	storageURL := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/myacct"

	resp, err := ts.Client().Get(ts.URL + storageURL + apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("status=%d want 501 (no handler)", resp.StatusCode)
	}
}

func TestVMInvalidJSON(t *testing.T) {
	ts := newAzureTestServer(t)

	req, _ := http.NewRequest(http.MethodPut, ts.URL+armBasePath("bad")+apiVersion,
		bytes.NewBufferString(`{not json`))
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status=%d want 400", resp.StatusCode)
	}
}
