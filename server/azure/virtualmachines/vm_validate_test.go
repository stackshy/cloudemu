package virtualmachines_test

import (
	"net/http/httptest"

	"encoding/json"
	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	"net/http"
	"strings"
	"testing"
)

const (
	validNICID   = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/n"
	validNIC     = `{"networkInterfaces":[{"id":"` + validNICID + `"}]}`
	validImage   = `{"imageReference":{"publisher":"Canonical","offer":"o","sku":"s","version":"latest"},"osDisk":{"createOption":"FromImage"}}`
	validOSProf  = `{"computerName":"vm","adminUsername":"u"}`
	validVMSize  = `{"vmSize":"Standard_D2s_v3"}`
	nicConfigs   = `{"networkApiVersion":"2020-11-01","networkInterfaceConfigurations":[{"name":"nic","properties":{"primary":true,"ipConfigurations":[{"name":"ip","properties":{"subnet":{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/virtualNetworks/v/subnets/s"}}}]}}]}`
	imageByID    = `{"imageReference":{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/images/custom"},"osDisk":{"createOption":"FromImage"}}`
	attachedDisk = `{"osDisk":{"createOption":"Attach","osType":"Linux","managedDisk":{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/d"}}}`
)

func putVMBody(t *testing.T, name, props string) (int, string) {
	t.Helper()

	ts := newAzureTestServer(t)
	putNIC(t, ts, validNICID)

	req, _ := http.NewRequest(http.MethodPut, ts.URL+armBasePath(name)+apiVersion,
		strings.NewReader(`{"location":"eastus","properties":`+props+`}`))
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var out struct {
		Error struct{ Code, Message string }
	}

	_ = json.NewDecoder(resp.Body).Decode(&out)

	return resp.StatusCode, out.Error.Code + ": " + out.Error.Message
}

func TestVMPutValidation(t *testing.T) {
	tests := []struct {
		name  string
		props string
		want  string // empty = accepted
	}{
		{"empty properties", `{}`, "hardwareProfile.vmSize"},
		{"missing vmSize", `{"hardwareProfile":{},"storageProfile":` + validImage + `,"osProfile":` + validOSProf + `,"networkProfile":` + validNIC + `}`, "hardwareProfile.vmSize"},
		{"missing storageProfile", `{"hardwareProfile":` + validVMSize + `,"osProfile":` + validOSProf + `,"networkProfile":` + validNIC + `}`, "'storageProfile'"},
		{"storageProfile without image or attach", `{"hardwareProfile":` + validVMSize + `,"storageProfile":{"osDisk":{"createOption":"FromImage"}},"osProfile":` + validOSProf + `,"networkProfile":` + validNIC + `}`, "storageProfile.imageReference"},
		{"image without osProfile", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage + `,"networkProfile":` + validNIC + `}`, "'osProfile'"},
		{"missing networkProfile", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage + `,"osProfile":` + validOSProf + `}`, "networkProfile.networkInterfaces"},
		{"empty NIC list", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage + `,"osProfile":` + validOSProf + `,"networkProfile":{"networkInterfaces":[]}}`, "networkProfile.networkInterfaces"},
		{"networkInterfaceConfigurations form", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage + `,"osProfile":` + validOSProf + `,"networkProfile":` + nicConfigs + `}`, ""},
		{"image by id needs no osProfile", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + imageByID + `,"networkProfile":` + validNIC + `}`, ""},
		{"flex scale set member", `{"virtualMachineScaleSet":{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachineScaleSets/f"}}`, ""},
		{"empty configurations list", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage + `,"osProfile":` + validOSProf + `,"networkProfile":{"networkApiVersion":"2020-11-01","networkInterfaceConfigurations":[]}}`, "networkProfile.networkInterfaces"},
		{"complete image VM", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage + `,"osProfile":` + validOSProf + `,"networkProfile":` + validNIC + `}`, ""},
		{"attach VM needs no osProfile (passes validation, disk lookup 404s)", `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + attachedDisk + `,"networkProfile":` + validNIC + `}`, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := putVMBody(t, "v", tc.props)

			if tc.want == "" {
				if code != http.StatusCreated && !strings.Contains(tc.name, "attach") {
					t.Fatalf("want 201, got %d %s", code, msg)
				}

				if code == http.StatusBadRequest {
					t.Fatalf("want 201, got %d %s", code, msg)
				}

				return
			}

			if code != http.StatusBadRequest || !strings.HasPrefix(msg, "InvalidParameter: Required parameter '") ||
				!strings.Contains(msg, tc.want) || !strings.HasSuffix(msg, "is missing (null).") {
				t.Fatalf("want 400 InvalidParameter naming %s, got %d %s", tc.want, code, msg)
			}
		})
	}
}

// TestVMGetPutRoundTrip PUTs the body of a GET back for VMs created through
// each accepted shape and expects the re-PUT to be accepted.
func TestVMGetPutRoundTrip(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "n-attach", "n-image-id")
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, Disks: cloudP.VirtualMachines,
	}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	dreq, _ := http.NewRequest(http.MethodPut, ts.URL+"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/d?api-version=2023-10-02",
		strings.NewReader(`{"location":"eastus","properties":{"creationData":{"createOption":"Empty"},"diskSizeGB":16}}`))
	dreq.Header.Set("Content-Type", "application/json")

	dresp, err := ts.Client().Do(dreq)
	if err != nil || dresp.StatusCode >= http.StatusBadRequest {
		t.Fatalf("create disk: %v", err)
	}

	dresp.Body.Close()

	bodies := map[string]string{
		"attach":      `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + attachedDisk + `,"networkProfile":` + validNIC + `}`,
		"nic-configs": `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + validImage + `,"osProfile":` + validOSProf + `,"networkProfile":` + nicConfigs + `}`,
		"image-id":    `{"hardwareProfile":` + validVMSize + `,"storageProfile":` + imageByID + `,"networkProfile":` + validNIC + `}`,
	}

	for name, props := range bodies {
		// An interface attaches to one VM.
		props = strings.Replace(props, validNICID, validNICID+"-"+name, 1)

		do := func(method, body string) (int, map[string]any) {
			req, _ := http.NewRequest(method, ts.URL+armBasePath(name)+apiVersion, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")

			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			var out map[string]any

			_ = json.NewDecoder(resp.Body).Decode(&out)

			return resp.StatusCode, out
		}

		if code, out := do(http.MethodPut, `{"location":"eastus","properties":`+props+`}`); code != http.StatusCreated {
			t.Fatalf("%s create: %d %v", name, code, out)
		}

		code, got := do(http.MethodGet, "")
		if code != http.StatusOK {
			t.Fatalf("%s get: %d", name, code)
		}

		if name == "nic-configs" {
			np, _ := got["properties"].(map[string]any)["networkProfile"].(map[string]any)
			if cfgs, _ := np["networkInterfaceConfigurations"].([]any); len(cfgs) != 1 {
				t.Errorf("networkInterfaceConfigurations not echoed on GET: %v", np)
			}
		}

		again, _ := json.Marshal(got)
		if code, out := do(http.MethodPut, string(again)); code != http.StatusOK {
			t.Errorf("%s re-PUT of GET body: %d %v", name, code, out)
		}
	}
}
