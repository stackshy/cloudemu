package virtualmachines_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	validNIC     = `{"networkInterfaces":[{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/n"}]}`
	validImage   = `{"imageReference":{"publisher":"Canonical","offer":"o","sku":"s","version":"latest"},"osDisk":{"createOption":"FromImage"}}`
	validOSProf  = `{"computerName":"vm","adminUsername":"u"}`
	validVMSize  = `{"vmSize":"Standard_D2s_v3"}`
	attachedDisk = `{"osDisk":{"createOption":"Attach","osType":"Linux","managedDisk":{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/d"}}}`
)

func putVMBody(t *testing.T, name, props string) (int, string) {
	t.Helper()

	ts := newAzureTestServer(t)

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
