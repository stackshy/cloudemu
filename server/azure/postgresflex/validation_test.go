package postgresflex_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestServerRefusesInvalidCreateAndUpdate follows the repro in issue #2779:
// invalid creates and an update that lowers the version and shrinks storage
// answer 400 and leave no state behind.
func TestServerRefusesInvalidCreateAndUpdate(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{PostgresFlex: cloudP.PostgresFlex}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, "rg-1")

	const base = "/subscriptions/" + subID + "/resourceGroups/rg-1/providers/Microsoft.DBforPostgreSQL/flexibleServers"

	pg1 := `{"location":"eastus","properties":{"administratorLogin":"pgadm",` +
		`"administratorLoginPassword":"P@ssw0rd1234","version":"16"}}`

	resp := doReq(t, ts, http.MethodPut, ts.URL+base+"/pg1?api-version=2024-08-01", pg1)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create pg1: status %d, want 202", resp.StatusCode)
	}

	invalid := []struct {
		name, server, body string
	}{
		{"unknown version tier storage and backup retention", "odd",
			`{"location":"eastus","sku":{"name":"nope","tier":"Nope"},"properties":{"version":"99",` +
				`"storage":{"storageSizeGB":7},"backup":{"backupRetentionDays":500}}}`},
		{"zone redundant HA on Burstable", "burst",
			`{"location":"eastus","sku":{"name":"Standard_B1ms","tier":"Burstable"},"properties":{` +
				`"administratorLogin":"a","administratorLoginPassword":"P@ssw0rd1234","highAvailability":{` +
				`"mode":"ZoneRedundant"}}}`},
		{"missing administrator", "nologin", `{"location":"eastus","properties":{}}`},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			resp := doReq(t, ts, http.MethodPut, ts.URL+base+"/"+tc.server+"?api-version=2024-08-01", tc.body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("create %s: status %d, want 400", tc.server, resp.StatusCode)
			}

			get := doReq(t, ts, http.MethodGet, ts.URL+base+"/"+tc.server+"?api-version=2024-08-01", "")
			get.Body.Close()
			if get.StatusCode != http.StatusNotFound {
				t.Fatalf("refused create left %s behind: GET status %d, want 404", tc.server, get.StatusCode)
			}
		})
	}

	resp = doReq(t, ts, http.MethodPatch, ts.URL+base+"/pg1?api-version=2024-08-01",
		`{"properties":{"version":"11","storage":{"storageSizeGB":1}}}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid update: status %d, want 400", resp.StatusCode)
	}

	resp = doReq(t, ts, http.MethodGet, ts.URL+base+"/pg1?api-version=2024-08-01", "")
	gotBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read get pg1: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get pg1: status %d, want 200", resp.StatusCode)
	}

	got := string(gotBytes)
	if !strings.Contains(got, `"version":"16"`) || !strings.Contains(got, `"storageSizeGB":32`) {
		t.Fatalf("refused update changed pg1: %s", got)
	}
}
