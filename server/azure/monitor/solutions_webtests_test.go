package monitor_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/server/azure/monitor"
)

func TestSolutionLifecycle(t *testing.T) {
	ts := newFullServer(t)
	url := parityRG + "/providers/Microsoft.OperationsManagement/solutions/ContainerInsights(wsmon1)?api-version=2015-11-01-preview"
	plan := `"plan":{"name":"ContainerInsights(wsmon1)","publisher":"Microsoft","product":"OMSGallery/ContainerInsights","promotionCode":""}`

	code, got := doJSON(t, ts, http.MethodPut, url, `{"location":"westus2",`+plan+`,"properties":{}}`)
	if code != http.StatusBadRequest {
		t.Fatalf("PUT without workspace = %d %v", code, got)
	}

	ghost := `{"location":"westus2",` + plan + `,"properties":{"workspaceResourceId":"` + parityRG +
		`/providers/Microsoft.OperationalInsights/workspaces/ghost"}}`
	if code, got := doJSON(t, ts, http.MethodPut, url, ghost); code != http.StatusBadRequest {
		t.Fatalf("PUT with missing workspace = %d %v", code, got)
	}

	body := `{"location":"westus2",` + plan + `,"properties":{"workspaceResourceId":"` + parityWS + `"}}`

	code, got = doJSON(t, ts, http.MethodPut, url, body)
	if code != http.StatusCreated || got["type"] != "Microsoft.OperationsManagement/solutions" {
		t.Fatalf("PUT = %d %v", code, got)
	}

	if p, _ := got["plan"].(map[string]any); p["product"] != "OMSGallery/ContainerInsights" {
		t.Fatalf("plan not echoed: %v", got["plan"])
	}

	if code, _ := doJSON(t, ts, http.MethodPut, url, body); code != http.StatusOK {
		t.Fatalf("second PUT = %d, want 200", code)
	}

	code, got = doJSON(t, ts, http.MethodPatch, url, `{"tags":{"env":"dev"}}`)
	if tags, _ := got["tags"].(map[string]any); code != http.StatusOK || tags["env"] != "dev" {
		t.Fatalf("PATCH = %d %v", code, got)
	}

	code, got = doJSON(t, ts, http.MethodGet, "/subscriptions/sub-1/providers/Microsoft.OperationsManagement/solutions?api-version=2015-11-01-preview", "")
	if v, _ := got["value"].([]any); code != http.StatusOK || len(v) != 1 {
		t.Fatalf("list = %d %v", code, got)
	}

	if code, _ := doJSON(t, ts, http.MethodDelete, url, ""); code != http.StatusOK {
		t.Fatalf("DELETE = %d", code)
	}

	if code, _ := doJSON(t, ts, http.MethodDelete, url, ""); code != http.StatusNoContent {
		t.Fatalf("second DELETE = %d, want 204", code)
	}
}

func TestWebTestLifecycle(t *testing.T) {
	ts := newFullServer(t)
	url := parityRG + "/providers/Microsoft.Insights/webtests/wt1?api-version=2022-06-15"

	bad := `{"location":"westus2","properties":{"SyntheticMonitorId":"wt1","Name":"wt1","Kind":"standard","Locations":[]}}`
	if code, got := doJSON(t, ts, http.MethodPut, url, bad); code != http.StatusBadRequest {
		t.Fatalf("PUT without locations = %d %v", code, got)
	}

	body := `{"location":"westus2","kind":"standard","properties":{"SyntheticMonitorId":"wt1","Name":"wt1","Kind":"standard",` +
		`"Enabled":true,"Frequency":300,"Timeout":30,"Locations":[{"Id":"us-va-ash-azr"}],` +
		`"Request":{"RequestUrl":"https://example.com","HttpVerb":"GET"}}}`

	code, got := doJSON(t, ts, http.MethodPut, url, body)
	props, _ := got["properties"].(map[string]any)

	if code != http.StatusOK || got["kind"] != "standard" || props["provisioningState"] != "Succeeded" {
		t.Fatalf("PUT = %d %v", code, got)
	}

	if code, got := doJSON(t, ts, http.MethodGet, url, ""); code != http.StatusOK || got["type"] != "Microsoft.Insights/webtests" {
		t.Fatalf("GET = %d %v", code, got)
	}

	if code, _ := doJSON(t, ts, http.MethodDelete, url, ""); code != http.StatusOK {
		t.Fatalf("DELETE = %d", code)
	}
}

func TestAutoscaleCapacityRejected(t *testing.T) {
	ts := newFullServer(t)
	url := parityRG + "/providers/Microsoft.Insights/autoscaleSettings/as1?api-version=2022-10-01"
	body := `{"location":"eastus","properties":{"enabled":true,"targetResourceUri":"x","profiles":[` +
		`{"name":"p","capacity":{"minimum":"3","maximum":"2","default":"2"},"rules":[]}]}}`

	if code, got := doJSON(t, ts, http.MethodPut, url, body); code != http.StatusBadRequest {
		t.Fatalf("PUT = %d %v, want 400", code, got)
	}
}

// TestLegacyHandlerStateImports loads the blob the monitor and diagnostic
// settings handlers wrote before the insights store kept their state.
func TestLegacyHandlerStateImports(t *testing.T) {
	p := cloudemu.NewAzure()

	legacy := []map[string]any{{
		"subscription": "sub-1", "resourceGroup": "rg-1", "kind": "actionGroups", "name": "ag1",
		"location": "global", "properties": map[string]any{"groupShortName": "ag1"},
	}}
	raw, _ := json.Marshal(legacy)

	if err := monitor.New(p.Monitor, p.Insights).ImportState(raw); err != nil {
		t.Fatal(err)
	}

	if _, ok := p.Insights.Get("sub-1", "rg-1", "actionGroups", "ag1"); !ok {
		t.Fatal("legacy action group not imported")
	}

	diag := `[{"resourceUri":"subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm1",` +
		`"name":"d","properties":{"workspaceId":"w"}}]`
	if err := monitor.NewDiagnosticSettingsHandler(p.Insights).ImportState(json.RawMessage(diag)); err != nil {
		t.Fatal(err)
	}

	if _, ok := p.Insights.GetDiagnosticSetting("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm1", "d"); !ok {
		t.Fatal("legacy diagnostic setting not imported")
	}
}
