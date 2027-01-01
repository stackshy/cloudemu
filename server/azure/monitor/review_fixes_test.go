package monitor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
)

// newClockedVMServer runs the Azure server on a FakeClock far from the wall
// clock, with one VM (whose launch backfills datapoints at the fake time).
func newClockedVMServer(t *testing.T) *httptest.Server {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2022, 3, 1, 12, 0, 0, 0, time.UTC))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"), config.WithClock(clock))))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	nic := parityRG + "/providers/Microsoft.Network/networkInterfaces/nic1"
	vnet := parityRG + "/providers/Microsoft.Network/virtualNetworks/vn1"

	calls := [][2]string{
		{vnet + "?api-version=2023-09-01",
			`{"location":"westus2","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]},` +
				`"subnets":[{"name":"s1","properties":{"addressPrefix":"10.0.0.0/24"}}]}}`},
		{nic + "?api-version=2023-09-01",
			`{"location":"westus2","properties":{"ipConfigurations":[{"name":"ip","properties":{"subnet":{"id":"` + vnet + `/subnets/s1"}}}]}}`},
		{vmURI + vmAPIVer,
			`{"location":"westus2","properties":{"hardwareProfile":{"vmSize":"Standard_B1s"},` +
				`"storageProfile":{"imageReference":{"publisher":"Canonical","offer":"UbuntuServer","sku":"22.04-LTS","version":"latest"}},` +
				`"osProfile":{"computerName":"vm1","adminUsername":"u","adminPassword":"P@ssw0rd1234!"},` +
				`"networkProfile":{"networkInterfaces":[{"id":"` + nic + `"}]}}}`},
	}

	for _, c := range calls {
		if code, got := doJSON(t, ts, http.MethodPut, c[0], c[1]); code != http.StatusOK && code != http.StatusCreated {
			t.Fatalf("PUT %s = %d %v", c[0], code, got)
		}
	}

	return ts
}

func TestMetricsDefaultWindowUsesProviderClock(t *testing.T) {
	ts := newClockedVMServer(t)

	c, err := armmonitor.NewMetricsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	res, err := c.List(context.Background(), vmURI, &armmonitor.MetricsClientListOptions{Metricnames: to.Ptr("Percentage CPU")})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(deref(res.Timespan), "2022-03-01T11:00:00Z/") {
		t.Fatalf("timespan = %q, want the hour before the fake clock", deref(res.Timespan))
	}

	if data := res.Value[0].Timeseries[0].Data; len(data) == 0 {
		t.Fatal("no datapoints in the default window under a FakeClock")
	}
}

func TestMetricsFullIntervalKeepsStart(t *testing.T) {
	ts := newClockedVMServer(t)

	c, err := armmonitor.NewMetricsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	res, err := c.List(context.Background(), vmURI, &armmonitor.MetricsClientListOptions{
		Metricnames: to.Ptr("Percentage CPU"),
		Timespan:    to.Ptr("2022-03-01T11:07:00Z/2022-03-01T12:05:00Z"),
		Interval:    to.Ptr("FULL"),
	})
	if err != nil {
		t.Fatal(err)
	}

	data := res.Value[0].Timeseries[0].Data
	if deref(res.Interval) != "FULL" || len(data) != 1 || !data[0].TimeStamp.Equal(time.Date(2022, 3, 1, 11, 7, 0, 0, time.UTC)) {
		t.Fatalf("FULL = %q %+v", deref(res.Interval), data)
	}
}

// webTestBody is the JSON armapplicationinsights.WebTestsClient.CreateOrUpdate
// sends for a WebTest (field names as in the 2022-06-15 REST spec).
func webTestBody(kind, props string) string {
	return `{"location":"westus2","kind":"` + kind + `","tags":{"hidden-link:` + parityRG +
		`/providers/Microsoft.Insights/components/ai1":"Resource"},"properties":{"SyntheticMonitorId":"wt-` + kind +
		`","Name":"wt-` + kind + `","Kind":"` + kind + `","Enabled":true,"Frequency":300,"Timeout":30,"RetryEnabled":true,` +
		`"Locations":[{"Id":"us-va-ash-azr"},{"Id":"emea-nl-ams-azr"}]` + props + `}}`
}

func TestWebTestSDKShapedCreates(t *testing.T) {
	ts := newFullServer(t)
	base := parityRG + "/providers/Microsoft.Insights/webtests/"

	cases := map[string]string{
		"standard": `,"Request":{"RequestUrl":"https://example.com","HttpVerb":"GET","ParseDependentRequests":false},` +
			`"ValidationRules":{"ExpectedHttpStatusCode":200,"SSLCheck":true,"SSLCertRemainingLifetimeCheck":7}`,
		"ping": `,"Configuration":{"WebTest":"<WebTest Name=\"wt-ping\" Enabled=\"True\" Timeout=\"30\" ` +
			`xmlns=\"http://microsoft.com/schemas/VisualStudio/TeamTest/2010\"><Items><Request Method=\"GET\" ` +
			`Url=\"https://example.com\" /></Items></WebTest>"}`,
	}

	for kind, props := range cases {
		url := base + "wt-" + kind + "?api-version=2022-06-15"

		code, got := doJSON(t, ts, http.MethodPut, url, webTestBody(kind, props))
		p, _ := got["properties"].(map[string]any)

		if code != http.StatusOK || got["kind"] != kind || p["SyntheticMonitorId"] != "wt-"+kind || p["provisioningState"] != "Succeeded" {
			t.Fatalf("%s: %d %v", kind, code, got)
		}
	}

	missing := strings.Replace(webTestBody("ping", ""), `"SyntheticMonitorId":"wt-ping",`, "", 1)
	if code, got := doJSON(t, ts, http.MethodPut, base+"wt-bad?api-version=2022-06-15", missing); code != http.StatusBadRequest {
		t.Fatalf("missing SyntheticMonitorId = %d %v", code, got)
	}
}

func TestDiagnosticSettingCategoryEnforcementScope(t *testing.T) {
	ts := newFullServer(t)
	diag := "/providers/microsoft.insights/diagnosticSettings/d?api-version=2021-05-01-preview"

	// A type outside the catalog takes any category.
	ns := parityRG + "/providers/Microsoft.EventHub/namespaces/ehns1"
	if code, got := doJSON(t, ts, http.MethodPut, ns+"?api-version=2024-01-01",
		`{"location":"westus2","sku":{"name":"Standard","tier":"Standard"}}`); code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("PUT namespace = %d %v", code, got)
	}

	if code, got := doJSON(t, ts, http.MethodPut, ns+diag,
		`{"properties":{"workspaceId":"`+parityWS+`","logs":[{"category":"DataDRLogs","enabled":true}]}}`); code != http.StatusOK {
		t.Fatalf("DataDRLogs = %d %v", code, got)
	}

	if code, got := doJSON(t, ts, http.MethodPut, parityWS+diag,
		`{"properties":{"workspaceId":"w1","logs":[{"category":"Jobs","enabled":true}]}}`); code != http.StatusBadRequest {
		t.Fatalf("malformed destination = %d %v", code, got)
	}
}

func TestMetricsTimespanForms(t *testing.T) {
	ts := newClockedVMServer(t)
	base := vmURI + "/providers/Microsoft.Insights/metrics?api-version=2023-10-01&metricnames=Percentage%20CPU&timespan="

	cases := []struct {
		timespan, want string
		status         int
	}{
		{"2022-03-01T11:00:00Z/PT30M", "2022-03-01T11:00:00Z/2022-03-01T11:30:00Z", http.StatusOK},
		{"PT30M/2022-03-01T12:00:00Z", "2022-03-01T11:30:00Z/2022-03-01T12:00:00Z", http.StatusOK},
		{"PT2H", "2022-03-01T10:00:00Z/2022-03-01T12:00:00Z", http.StatusOK},
		{"2022-03-01T11%253A00%253A00.5/2022-03-01T12%253A00%253A00", "2022-03-01T11:00:00Z/2022-03-01T12:00:00Z", http.StatusOK},
		{"2022-03-01/2022-03-02", "2022-03-01T00:00:00Z/2022-03-02T00:00:00Z", http.StatusOK},
		{"2022-03-01T12:00:00Z/2022-03-01T11:00:00Z", "", http.StatusBadRequest},
		{"2022-03-01T11:00:00Z/soon", "", http.StatusBadRequest},
		{"later/2022-03-01T11:00:00Z", "", http.StatusBadRequest},
		{"yesterday/today", "", http.StatusBadRequest},
	}

	for _, tc := range cases {
		code, got := doJSON(t, ts, http.MethodGet, base+tc.timespan, "")
		if code != tc.status || (tc.want != "" && got["timespan"] != tc.want) {
			t.Errorf("timespan %q = %d %v, want %d %q", tc.timespan, code, got["timespan"], tc.status, tc.want)
		}
	}
}

func TestTestNotificationStatusErrors(t *testing.T) {
	ts := newFullServer(t)
	ag := parityRG + "/providers/Microsoft.Insights/actionGroups/ag1"

	if code, got := doJSON(t, ts, http.MethodPut, ag+"?api-version=2023-01-01",
		`{"location":"global","properties":{"groupShortName":"ag1","enabled":true}}`); code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("PUT ag = %d %v", code, got)
	}

	if code, _ := doJSON(t, ts, http.MethodGet, ag+"/notificationStatus/123?api-version=2023-01-01", ""); code != http.StatusNotFound {
		t.Fatalf("unknown notification = %d, want 404", code)
	}

	if code, _ := doJSON(t, ts, http.MethodPost, ag+"/createNotifications?api-version=2023-01-01", `{"alertType":"budget"}`); code != http.StatusBadRequest {
		t.Fatalf("no receivers = %d, want 400", code)
	}
}

func TestResourceGroupDeletePurgesInsightsState(t *testing.T) {
	p := cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	ws := parityRG + "/providers/Microsoft.OperationalInsights/workspaces/wsmon1"
	doJSON(t, ts, http.MethodPut, ws+"?api-version=2022-10-01", `{"location":"westus2"}`)

	if code, got := doJSON(t, ts, http.MethodPut, ws+"/providers/microsoft.insights/diagnosticSettings/d?api-version=2021-05-01-preview",
		`{"properties":{"workspaceId":"`+ws+`","logs":[{"category":"Audit","enabled":true}]}}`); code != http.StatusOK {
		t.Fatalf("PUT diag = %d %v", code, got)
	}

	doJSON(t, ts, http.MethodPut, parityRG+"/providers/Microsoft.Insights/actionGroups/ag1?api-version=2023-01-01",
		`{"location":"global","properties":{"groupShortName":"ag1"}}`)

	if code, _ := doJSON(t, ts, http.MethodDelete, "/subscriptions/sub-1/resourcegroups/rg-1?api-version=2021-04-01", ""); code >= 300 {
		t.Fatalf("DELETE rg = %d", code)
	}

	ag := insightsdriver.ResourceRef{Subscription: "sub-1", ResourceGroup: "rg-1", Type: insightsdriver.TypeActionGroups, Name: "ag1"}
	if _, err := p.Insights.GetResource(t.Context(), ag); !cerrors.IsNotFound(err) {
		t.Fatal("action group survives resource group delete")
	}

	if left, err := p.Insights.ListDiagnosticSettings(t.Context(), ws); err != nil || len(left) != 0 {
		t.Fatal("diagnostic setting survives resource group delete")
	}
}
